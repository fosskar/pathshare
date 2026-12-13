package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/fosskar/pathshare/internal/paths"
	"github.com/fosskar/pathshare/internal/server"
	"github.com/fosskar/pathshare/internal/store"
	"golang.org/x/term"
)

const (
	defaultListen = "0.0.0.0:8090"
	defaultSocket = "/run/pathshare/pathshare.sock"
	defaultState  = "/var/lib/pathshare/links.json"
)

func Run(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}

	var err error
	switch args[0] {
	case "serve":
		err = cmdServe(args[1:])
	case "add", "share":
		err = cmdAdd(args[1:])
	case "list", "ls":
		err = cmdList(args[1:])
	case "revoke", "rm":
		err = cmdRevoke(args[1:])
	case "prune":
		err = cmdPrune(args[1:])
	case "-h", "--help", "help":
		usage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", args[0])
		usage()
		return 2
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func usage() {
	fmt.Fprint(os.Stderr, `pathshare - temporary download links for local files and directories

Usage:
  pathshare serve   [--listen 0.0.0.0:8090] [--socket /run/pathshare/pathshare.sock]
                    [--state /var/lib/pathshare/links.json] --public-url https://share.example.com
                    --allow-root /tank/media [--allow-root ...]
  pathshare add     <path> [--ttl 24h] [--max-downloads 0] [--password] [--note "..."] [--json]
  pathshare list    [--all] [--json]
  pathshare revoke  <token-or-prefix>
  pathshare prune
`)
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ":") }
func (m *multiFlag) Set(v string) error {
	for _, part := range strings.Split(v, ":") {
		part = strings.TrimSpace(part)
		if part != "" {
			*m = append(*m, part)
		}
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", envOr("PATHSHARE_LISTEN", defaultListen), "public HTTP listen address")
	socketPath := fs.String("socket", envOr("PATHSHARE_SOCKET", defaultSocket), "admin Unix socket path")
	statePath := fs.String("state", envOr("PATHSHARE_STATE", defaultState), "JSON link state file path")
	publicURL := fs.String("public-url", envOr("PATHSHARE_PUBLIC_URL", ""), "public base URL (such as https://share.example.com)")
	var allowRoots multiFlag
	if envRoots := os.Getenv("PATHSHARE_ALLOW_ROOTS"); envRoots != "" {
		_ = allowRoots.Set(envRoots)
	}
	fs.Var(&allowRoots, "allow-root", "allowed root directory (repeatable or colon-separated)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *publicURL == "" {
		return errors.New("--public-url (or PATHSHARE_PUBLIC_URL) is required")
	}

	roots, err := paths.NormalizeRoots(allowRoots)
	if err != nil {
		return fmt.Errorf("allow-root: %w", err)
	}

	st, err := store.Open(*statePath)
	if err != nil {
		return err
	}
	defer st.Close()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	srv := &server.Server{
		Store:     st,
		Roots:     roots,
		PublicURL: *publicURL,
		Logger:    logger,
	}

	if err := os.MkdirAll(filepath.Dir(*socketPath), 0o750); err != nil {
		return fmt.Errorf("mkdir socket dir: %w", err)
	}
	_ = os.Remove(*socketPath)
	unixLn, err := net.Listen("unix", *socketPath)
	if err != nil {
		return fmt.Errorf("listen unix %s: %w", *socketPath, err)
	}
	defer func() {
		_ = unixLn.Close()
		_ = os.Remove(*socketPath)
	}()
	if err := os.Chmod(*socketPath, 0o660); err != nil {
		return fmt.Errorf("chmod unix socket: %w", err)
	}

	tcpLn, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("listen tcp %s: %w", *listen, err)
	}
	defer tcpLn.Close()

	publicHTTP := &http.Server{
		Handler:           srv.PublicHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	adminHTTP := &http.Server{
		Handler:           srv.AdminHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() {
		logger.Info("serving public downloads", "listen", *listen, "public_url", *publicURL, "roots", roots)
		if err := publicHTTP.Serve(tcpLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("public server: %w", err)
		}
	}()
	go func() {
		logger.Info("serving admin socket", "socket", *socketPath)
		if err := adminHTTP.Serve(unixLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("admin server: %w", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	select {
	case <-ctx.Done():
		logger.Info("shutting down")
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = publicHTTP.Shutdown(shutCtx)
		_ = adminHTTP.Shutdown(shutCtx)
		return nil
	case err := <-errCh:
		return err
	}
}

func unixClient(socketPath string) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socketPath)
			},
		},
		Timeout: 15 * time.Second,
	}
}

func doAPI(socketPath, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequest(method, "http://unix"+path, bodyReader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := unixClient(socketPath).Do(req)
	if err != nil {
		return fmt.Errorf("connect to pathshare daemon (%s): %w", socketPath, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errBody) == nil && errBody.Error != "" {
			return errors.New(errBody.Error)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func cmdAdd(args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	socketPath := fs.String("socket", envOr("PATHSHARE_SOCKET", defaultSocket), "admin Unix socket path")
	ttl := fs.String("ttl", "24h", "link lifetime (such as 30m, 24h, 7d)")
	maxDownloads := fs.Int("max-downloads", 0, "maximum download count (0 = unlimited)")
	askPassword := fs.Bool("password", false, "prompt for a link password")
	passwordStdin := fs.Bool("password-stdin", false, "read link password from stdin")
	note := fs.String("note", "", "optional note for list output")
	asJSON := fs.Bool("json", false, "output JSON")

	// allow flags after positional path (pathshare add /tank/media/foo.mkv --ttl 48h)
	reordered := reorderFlags(args, map[string]bool{
		"socket":        true,
		"ttl":           true,
		"max-downloads": true,
		"note":          true,
	})
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: pathshare add <path> [--ttl 24h] [--max-downloads 0] [--password] [--note ...]")
	}

	absPath, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return err
	}

	var password string
	switch {
	case *passwordStdin:
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		password = strings.TrimRight(string(b), "\r\n")
	case *askPassword:
		fmt.Fprint(os.Stderr, "Password: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		password = string(b)
	}

	var resp server.LinkResponse
	err = doAPI(*socketPath, http.MethodPost, "/api/links", server.CreateLinkRequest{
		Path:         absPath,
		TTL:          *ttl,
		MaxDownloads: *maxDownloads,
		Password:     password,
		Note:         *note,
	}, &resp)
	if err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(resp)
	}
	fmt.Println(resp.URL)
	return nil
}

func reorderFlags(args []string, takesValue map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") && takesValue[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func cmdList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	socketPath := fs.String("socket", envOr("PATHSHARE_SOCKET", defaultSocket), "admin Unix socket path")
	all := fs.Bool("all", false, "include expired and revoked links")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	q := ""
	if *all {
		q = "?all=1"
	}
	var links []server.LinkResponse
	if err := doAPI(*socketPath, http.MethodGet, "/api/links"+q, nil, &links); err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(links)
	}

	now := time.Now().UTC()
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "TOKEN\tEXPIRES\tDL\tPASS\tPATH\tNOTE")
	for _, l := range links {
		exp := server.FormatExpiry(l.ExpiresAt, now)
		if l.RevokedAt != nil {
			exp = "revoked"
		}
		dl := fmt.Sprintf("%d", l.Downloads)
		if l.MaxDownloads > 0 {
			dl = fmt.Sprintf("%d/%d", l.Downloads, l.MaxDownloads)
		}
		pass := "-"
		if l.HasPassword {
			pass = "yes"
		}
		p := l.Path
		if l.IsDir {
			p += "/"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", l.Token, exp, dl, pass, p, l.Note)
	}
	return tw.Flush()
}

func cmdRevoke(args []string) error {
	fs := flag.NewFlagSet("revoke", flag.ContinueOnError)
	socketPath := fs.String("socket", envOr("PATHSHARE_SOCKET", defaultSocket), "admin Unix socket path")
	reordered := reorderFlags(args, map[string]bool{"socket": true})
	if err := fs.Parse(reordered); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: pathshare revoke <token-or-prefix>")
	}
	var resp map[string]string
	if err := doAPI(*socketPath, http.MethodDelete, "/api/links/"+fs.Arg(0), nil, &resp); err != nil {
		return err
	}
	fmt.Printf("revoked %s\n", resp["revoked"])
	return nil
}

func cmdPrune(args []string) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	socketPath := fs.String("socket", envOr("PATHSHARE_SOCKET", defaultSocket), "admin Unix socket path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var resp map[string]int64
	if err := doAPI(*socketPath, http.MethodPost, "/api/prune", nil, &resp); err != nil {
		return err
	}
	fmt.Printf("pruned %d link(s)\n", resp["pruned"])
	return nil
}

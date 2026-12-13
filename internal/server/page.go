package server

import (
	"fmt"
	"html/template"
	"io/fs"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fosskar/pathshare/internal/paths"
)

type dirEntryView struct {
	RelPath string
	Href    string
	Size    string
}

type pageData struct {
	Token         string
	Name          string
	IsDir         bool
	Locked        bool
	WrongPassword bool
	Size          string
	FileCount     int
	ExpiresIn     string
	ExpiresAt     string
	Downloads     string
	DownloadURL   string
	Files         []dirEntryView
}

var previewTmpl = template.Must(template.New("preview").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>{{if .Locked}}Protected Download{{else}}{{.Name}}{{end}} - pathshare</title>
<style>
  :root {
    --bg: #0f1115;
    --card: #171a21;
    --border: #262b36;
    --text: #e6e9ef;
    --muted: #8b93a7;
    --accent: #5e81ac;
    --accent-hover: #7297c5;
    --danger: #bf616a;
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    min-height: 100vh;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 24px;
    background: var(--bg);
    color: var(--text);
    font: 15px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  }
  .card {
    width: 100%;
    max-width: 640px;
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 12px;
    padding: 28px;
    box-shadow: 0 12px 32px rgba(0, 0, 0, 0.35);
  }
  .badge {
    display: inline-block;
    font-size: 12px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.06em;
    color: var(--muted);
    margin-bottom: 6px;
  }
  h1 {
    margin: 0 0 14px;
    font-size: 20px;
    word-break: break-word;
  }
  .meta {
    display: flex;
    flex-wrap: wrap;
    gap: 16px;
    color: var(--muted);
    font-size: 13px;
    margin-bottom: 22px;
  }
  .btn {
    display: inline-block;
    padding: 10px 18px;
    border-radius: 8px;
    border: none;
    background: var(--accent);
    color: #fff;
    font-size: 15px;
    font-weight: 600;
    text-decoration: none;
    cursor: pointer;
  }
  .btn:hover { background: var(--accent-hover); }
  form { display: flex; gap: 10px; margin-top: 12px; }
  input[type="password"] {
    flex: 1;
    padding: 10px 12px;
    border-radius: 8px;
    border: 1px solid var(--border);
    background: var(--bg);
    color: var(--text);
    font-size: 15px;
  }
  .err {
    color: var(--danger);
    font-size: 13px;
    margin-top: 10px;
  }
  table {
    width: 100%;
    border-collapse: collapse;
    margin-top: 22px;
    font-size: 14px;
  }
  th, td {
    text-align: left;
    padding: 8px 6px;
    border-top: 1px solid var(--border);
  }
  th { color: var(--muted); font-weight: 500; font-size: 12px; text-transform: uppercase; }
  td.sz { text-align: right; color: var(--muted); white-space: nowrap; }
  td a { color: var(--text); text-decoration: none; word-break: break-word; }
  td a:hover { color: var(--accent-hover); text-decoration: underline; }
</style>
</head>
<body>
  <main class="card">
    {{if .Locked}}
      <div class="badge">Protected Link</div>
      <h1>Password required</h1>
      <form method="post" action="/s/{{.Token}}">
        <input type="password" name="password" placeholder="Enter password" required autofocus>
        <button class="btn" type="submit">Unlock</button>
      </form>
      {{if .WrongPassword}}
        <div class="err">Incorrect password.</div>
      {{end}}
    {{else}}
      <div class="badge">{{if .IsDir}}Folder{{else}}File{{end}}</div>
      <h1>{{.Name}}</h1>
      <div class="meta">
        <span>Size: {{.Size}}</span>
        {{if .IsDir}}<span>Files: {{.FileCount}}</span>{{end}}
        <span title="{{.ExpiresAt}}">Expires in {{.ExpiresIn}}</span>
        {{if .Downloads}}<span>Downloads: {{.Downloads}}</span>{{end}}
      </div>
      <a class="btn" href="{{.DownloadURL}}">{{if .IsDir}}Download all (.zip){{else}}Download{{end}}</a>
      {{if .Files}}
        <table>
          <thead><tr><th>File</th><th style="text-align:right">Size</th></tr></thead>
          <tbody>
            {{range .Files}}
              <tr>
                <td><a href="{{.Href}}">{{.RelPath}}</a></td>
                <td class="sz">{{.Size}}</td>
              </tr>
            {{end}}
          </tbody>
        </table>
      {{end}}
    {{end}}
  </main>
</body>
</html>
`))

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func (s *Server) listDirEntries(dirPath, token string) ([]dirEntryView, int64) {
	var (
		entries []dirEntryView
		total   int64
	)
	_ = filepath.WalkDir(dirPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		_, info, err := paths.ResolveAllowed(p, s.Roots)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dirPath, p)
		if err != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		parts := strings.Split(slashRel, "/")
		for i, part := range parts {
			parts[i] = url.PathEscape(part)
		}
		total += info.Size()
		entries = append(entries, dirEntryView{
			RelPath: slashRel,
			Href:    "/s/" + token + "/file/" + strings.Join(parts, "/"),
			Size:    formatBytes(info.Size()),
		})
		return nil
	})
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].RelPath < entries[j].RelPath
	})
	return entries, total
}

func formatExpiresAt(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

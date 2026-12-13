package server

import (
	"fmt"
	"html/template"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/fosskar/pathshare/internal/paths"
)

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
    max-width: 480px;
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
    gap: 14px;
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
      <div class="badge">{{if .IsDir}}Folder (.zip){{else}}File{{end}}</div>
      <h1>{{.Name}}</h1>
      <div class="meta">
        <span>Size: {{.Size}}</span>
        {{if .IsDir}}<span>Files: {{.FileCount}}</span>{{end}}
        <span title="{{.ExpiresAt}}">Expires in {{.ExpiresIn}}</span>
        {{if .Downloads}}<span>Downloads: {{.Downloads}}</span>{{end}}
      </div>
      <a class="btn" href="{{.DownloadURL}}">{{if .IsDir}}Download (.zip){{else}}Download{{end}}</a>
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

func (s *Server) dirStats(dirPath string) (int, int64) {
	var (
		count int
		total int64
	)
	_ = filepath.WalkDir(dirPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		_, info, err := paths.ResolveAllowed(p, s.Roots)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		count++
		total += info.Size()
		return nil
	})
	return count, total
}

func formatExpiresAt(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

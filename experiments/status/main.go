// Command status serves the box's status page from /run/gantry/status.json,
// the file launch keeps current (D53). It reads the file on every request
// and holds no state of its own.
package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"os"
	"time"
)

//go:embed page.html
var files embed.FS

var page = template.Must(template.New("page.html").Funcs(template.FuncMap{
	"ago":   ago,
	"short": func(s string) string { return s[:min(len(s), 12)] },
}).ParseFS(files, "page.html"))

// Status mirrors the fields of /run/gantry/status.json this page shows.
type Status struct {
	Hostname  string    `json:"hostname"`
	Image     string    `json:"image"`
	Booted    time.Time `json:"booted"`
	Refreshed time.Time `json:"refreshed"`
	Sync      struct {
		Finished time.Time `json:"finished"`
		OK       bool      `json:"ok"`
		Error    string    `json:"error"`
	} `json:"sync"`
	Experiments []struct {
		Name    string `json:"name"`
		URL     string `json:"url"`
		Public  bool   `json:"public"`
		Static  bool   `json:"static"`
		Source  string `json:"source"`
		Release string `json:"release"`
		Commit  string `json:"commit"`
		Pinned  bool   `json:"pinned"`
		State   string `json:"state"`
		Healthy bool   `json:"healthy"`
		Problem string `json:"problem"`
	} `json:"experiments"`
}

func main() {
	file := os.Getenv("STATUS_FILE")
	if file == "" {
		file = "/run/gantry/status.json"
	}
	addr := net.JoinHostPort(os.Getenv("HOST"), os.Getenv("PORT"))
	log.Printf("status: listening on %s, reading %s", addr, file)
	log.Fatal(http.ListenAndServe(addr, handler(file)))
}

func handler(file string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /status.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, file)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		var st Status
		b, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(b, &st)
		}
		w.Header().Set("Cache-Control", "no-store")
		if err := page.Execute(w, map[string]any{"S": st, "Err": err, "Now": time.Now()}); err != nil {
			log.Printf("render: %v", err)
		}
	})
	return mux
}

// ago is the rough time since t: 45s, 12m, 5h3m, 2d4h.
func ago(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
}

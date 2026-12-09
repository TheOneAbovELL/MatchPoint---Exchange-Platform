// Command devweb serves the built web app and proxies /api to the API, doing
// natively what the nginx container does under Docker Compose.
//
//	devweb -dir apps/web/dist -listen :3000 -api http://127.0.0.1:8085
package main

import (
	"flag"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"time"
)

// Keep in step with infrastructure/docker/nginx.conf.
const contentSecurityPolicy = "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

func main() {
	dir := flag.String("dir", "apps/web/dist", "built web application")
	listen := flag.String("listen", "127.0.0.1:3000", "listen address")
	api := flag.String("api", "http://127.0.0.1:8085", "API base URL")
	flag.Parse()

	target, err := url.Parse(*api)
	if err != nil {
		log.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host // the WebSocket origin check compares against it
	}}
	if _, err := os.Stat(filepath.Join(*dir, "index.html")); err != nil {
		log.Fatalf("no built app in %s: %v", *dir, err)
	}
	files := http.FileServer(http.Dir(*dir))

	mux := http.NewServeMux()
	mux.Handle("/api/", proxy)
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Client side routes all resolve to the single page.
		clean := path.Clean("/" + r.URL.Path)
		if info, err := os.Stat(filepath.Join(*dir, filepath.FromSlash(clean))); err != nil || info.IsDir() {
			r.URL.Path = "/"
		}
		files.ServeHTTP(w, r)
	}))
	server := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("web on %s, proxying /api to %s", *listen, *api)
	log.Fatal(server.ListenAndServe())
}

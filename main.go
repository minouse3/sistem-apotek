package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"

	"github.com/minouse3/sistem-apotek/internal/auth"
	"github.com/minouse3/sistem-apotek/internal/laporan"
	"github.com/minouse3/sistem-apotek/internal/middleware"
	"github.com/minouse3/sistem-apotek/internal/obat"
	"github.com/minouse3/sistem-apotek/internal/opname"
	"github.com/minouse3/sistem-apotek/internal/penerimaan"
	"github.com/minouse3/sistem-apotek/internal/pos"
	"github.com/minouse3/sistem-apotek/internal/retur"
	"github.com/minouse3/sistem-apotek/internal/view"
)

//go:embed templates static
var appFiles embed.FS

var appTemplates = []string{
	"templates/home.html",
	"templates/forbidden.html",
	"templates/laporan/stok.html",
	"templates/laporan/batch_audit.html",
	"templates/laporan/laba_kotor.html",
	"templates/obat/daftar.html",
	"templates/obat/detail.html",
	"templates/obat/form.html",
	"templates/obat/kemasan.html",
	"templates/obat/satuan.html",
	"templates/karyawan/daftar.html",
	"templates/karyawan/form.html",
	"templates/karyawan/akun.html",
	"templates/penerimaan/pbf.html",
	"templates/penerimaan/receiving_list.html",
	"templates/penerimaan/receiving_form.html",
	"templates/penerimaan/receiving_detail.html",
	"templates/pos/kasir.html",
	"templates/pos/riwayat.html",
	"templates/pos/struk.html",
	"templates/pos/shift.html",
	"templates/retur/daftar.html",
	"templates/retur/baru.html",
	"templates/retur/detail.html",
	"templates/opname/daftar.html",
	"templates/opname/hitung.html",
	"templates/opname/detail.html",
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot load .env: check file permissions and syntax")
	}

	pool, err := openDatabase()
	if err != nil {
		return err
	}
	defer pool.Close()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	loginTmpl, err := template.ParseFS(appFiles, "templates/login.html")
	if err != nil {
		return fmt.Errorf("parse login template: %w", err)
	}

	renderer, err := view.NewRenderer(appFiles, appTemplates...)
	if err != nil {
		return fmt.Errorf("parse application pages: %w", err)
	}
	middleware.SetForbiddenHandler(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		renderer.Render(w, http.StatusForbidden, "templates/forbidden.html", view.NewPageMeta(user, "Akses Ditolak", ""))
	})

	staticFiles, err := fs.Sub(appFiles, "static")
	if err != nil {
		return fmt.Errorf("load static files: %w", err)
	}

	accounts := auth.New(pool, loginTmpl.Lookup("login.html"), os.Getenv("APP_ENV") == "production", os.Getenv("SESSION_SECRET"))
	shifts := auth.NewShiftService(pool)
	laporanHandler := laporan.NewHandler(pool, renderer)
	obatHandler := obat.NewHandler(pool, renderer, accounts)
	penerimaanHandler := penerimaan.NewHandler(pool, renderer)
	posHandler := pos.NewHandler(pool, renderer)
	shiftHandler := pos.NewShiftHandler(shifts, renderer)
	returHandler := retur.NewHandler(pool, renderer)
	opnameHandler := opname.NewHandler(pool, renderer)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", accounts.LoginPage)
	mux.HandleFunc("POST /login", accounts.SubmitLogin)
	for _, asset := range []string{
		"static/css/custom.css",
		"static/js/login.js",
		"static/vendor/bootstrap/bootstrap.min.css",
		"static/vendor/phosphor/eye-bold.svg",
		"static/vendor/phosphor/eye-slash-bold.svg",
		"static/vendor/roboto/roboto-latin-wght-normal.woff2",
	} {
		assetPath := asset
		mux.HandleFunc("GET /login/"+assetPath, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, appFiles, assetPath)
		})
	}

	// App static assets require an active session and exclude directories or metadata files.
	mux.Handle("GET /static/", middleware.Require(accounts, staticAssetHandler(staticFiles)))
	mux.Handle("POST /logout", middleware.Require(accounts, http.HandlerFunc(accounts.Logout)))
	laporanHandler.Register(mux, accounts)
	obatHandler.Register(mux, accounts)
	penerimaanHandler.Register(mux, accounts)
	posHandler.Register(mux, accounts)
	shiftHandler.Register(mux, accounts)
	returHandler.Register(mux, accounts)
	opnameHandler.Register(mux, accounts)

	origin := http.NewCrossOriginProtection()
	origin.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Akses ditolak", http.StatusForbidden)
	}))

	server := &http.Server{
		Addr:              ":" + port,
		Handler:           securityHeaders(origin.Handler(mux)),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	log.Printf("server berjalan di :%s", port)
	return server.ListenAndServe()
}

func securityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}

func staticAssetHandler(files fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(r.URL.Path, "/static/")), "/")
		if rel == "" || strings.HasPrefix(rel, ".") {
			http.NotFound(w, r)
			return
		}
		base := path.Base(rel)
		if strings.HasPrefix(base, ".") || base == "LICENSE" {
			http.NotFound(w, r)
			return
		}
		info, err := fs.Stat(files, rel)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		http.ServeFileFS(w, r, files, rel)
	})
}

func openDatabase() (*pgxpool.Pool, error) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		return nil, errors.New("DB_DSN is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, errors.New("invalid DB_DSN: expected a PostgreSQL connection string")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("cannot connect to PostgreSQL using DB_DSN: %w", err)
	}
	return pool, nil
}

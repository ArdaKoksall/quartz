package quartz

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ArdaKoksall/quartz/assets"
)

//go:embed panel/index.html panel/panel.css panel/panel.js
var panelFiles embed.FS

const defaultPanelAddr = "127.0.0.1:5556"

// Panel serves the workspace database browser on 127.0.0.1:5556.
func Panel(ctx context.Context, output io.Writer) error {
	return PanelWithAddr(ctx, output, defaultPanelAddr)
}

// PanelWithAddr serves the workspace database browser on the given local address.
func PanelWithAddr(ctx context.Context, output io.Writer, addr string) error {
	if addr == "" {
		addr = defaultPanelAddr
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid panel address %q: expected host:port (for example %s)", addr, defaultPanelAddr)
	}
	if !isLoopbackHost(host) {
		return fmt.Errorf("panel address %q must use a local loopback host (127.0.0.1, localhost, or ::1)", addr)
	}

	database, err := loadDatabaseConfig()
	if err != nil {
		return err
	}
	config, err := pgxpool.ParseConfig(database.ConnString())
	if err != nil {
		return errors.New("invalid PostgreSQL connection configuration for the panel")
	}
	config.ConnConfig = database
	if config.ConnConfig.RuntimeParams == nil {
		config.ConnConfig.RuntimeParams = make(map[string]string)
	}
	config.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	config.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return err
	}
	defer pool.Close()
	connectCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	err = pool.Ping(connectCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("connect to database %q: %w", database.Database, err)
	}

	network := "tcp4"
	if host == "::1" {
		network = "tcp6"
	}
	listener, err := net.Listen(network, addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	address := listener.Addr().String()
	store := panelStore{database: database.Database, pool: pool}
	server := &http.Server{
		Handler:           store.handler(address),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      12 * time.Second,
		IdleTimeout:       30 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()

	fmt.Fprintf(output, "Quartz Panel is running at http://%s\n", address)
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s panelStore) handler(address string) http.Handler {
	files, _ := fs.Sub(panelFiles, "panel")
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /logo.png", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(assets.Logo)
	})
	mux.HandleFunc("GET /api/tables", s.serveRelations)
	mux.HandleFunc("GET /api/tables/{id}", s.servePage)
	mux.HandleFunc("GET /api/migrations", s.serveMigrations)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowedPanelHost(r.Host, address) {
			http.Error(w, "Use the local address printed by Quartz.", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s panelStore) serveRelations(w http.ResponseWriter, r *http.Request) {
	relations, err := s.relations(r.Context())
	if err != nil {
		writePanelError(w, err)
		return
	}
	writePanelJSON(w, http.StatusOK, struct {
		Database string          `json:"database"`
		Tables   []panelRelation `json:"tables"`
	}{s.database, relations})
}

func (s panelStore) serveMigrations(w http.ResponseWriter, r *http.Request) {
	history, err := s.migrations(r.Context())
	if err != nil {
		writePanelError(w, err)
		return
	}
	writePanelJSON(w, http.StatusOK, history)
}

func (s panelStore) servePage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 32)
	if err != nil {
		writePanelJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid table ID."})
		return
	}
	query := r.URL.Query()
	params := panelQuery{
		search:     strings.TrimSpace(query.Get("search")),
		sortColumn: query.Get("sort"),
		descending: query.Get("direction") == "desc",
		offset:     panelInt(query.Get("offset"), 0, 0, 2147483547),
		limit:      panelInt(query.Get("limit"), 25, 1, 100),
	}
	page, err := s.page(r.Context(), uint32(id), params)
	if err != nil {
		writePanelError(w, err)
		return
	}
	writePanelJSON(w, http.StatusOK, page)
}

func allowedPanelHost(host, address string) bool {
	if host == address {
		return true
	}
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	return host == net.JoinHostPort("localhost", port) ||
		host == net.JoinHostPort("127.0.0.1", port) ||
		host == net.JoinHostPort("::1", port)
}

func panelInt(value string, fallback, low, high int) int {
	n, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return max(low, min(n, high))
}

func writePanelError(w http.ResponseWriter, err error) {
	status, message := http.StatusInternalServerError, "PostgreSQL could not complete this request."
	if errors.Is(err, pgx.ErrNoRows) {
		status, message = http.StatusNotFound, "This table is no longer available."
	} else if errors.Is(err, context.DeadlineExceeded) {
		status, message = http.StatusGatewayTimeout, "PostgreSQL took too long to respond."
	}
	writePanelJSON(w, status, map[string]string{"error": message})
}

func writePanelJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

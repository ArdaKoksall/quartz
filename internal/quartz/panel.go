package quartz

import (
	"context"
	"embed"
	"encoding/csv"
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
	"github.com/jackc/pgx/v5/pgconn"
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
		WriteTimeout:      15 * time.Second,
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
	if strings.EqualFold(host, "localhost") {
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
	mux.HandleFunc("GET /api/tables/{id}/export", s.serveExport)
	mux.HandleFunc("GET /api/migrations", s.serveMigrations)
	mux.HandleFunc("GET /api/schema", s.serveSchemaOverview)
	mux.HandleFunc("POST /api/query", s.serveQuery)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowedPanelHost(r.Host, address) {
			http.Error(w, "Use the local address printed by Quartz.", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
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

func (s panelStore) serveSchemaOverview(w http.ResponseWriter, r *http.Request) {
	overview, err := s.schemaOverview(r.Context())
	if err != nil {
		writePanelError(w, err)
		return
	}
	writePanelJSON(w, http.StatusOK, overview)
}

func (s panelStore) serveQuery(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writePanelJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type must be application/json."})
		return
	}
	var body struct {
		SQL string `json:"sql"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writePanelJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON request body."})
		return
	}
	sqlText := strings.TrimSpace(body.SQL)
	if sqlText == "" {
		writePanelJSON(w, http.StatusBadRequest, map[string]string{"error": "Enter a read-only SQL query."})
		return
	}
	result, err := s.runReadOnlyQuery(r.Context(), sqlText)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			msg := pgErr.Message
			if pgErr.Detail != "" {
				msg += " (" + pgErr.Detail + ")"
			}
			writePanelJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
			return
		}
		writePanelError(w, err)
		return
	}
	writePanelJSON(w, http.StatusOK, result)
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

func (s panelStore) serveExport(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 32)
	if err != nil {
		writePanelJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid table ID."})
		return
	}
	query := r.URL.Query()
	format := strings.ToLower(query.Get("format"))
	if format != "csv" && format != "json" {
		writePanelJSON(w, http.StatusBadRequest, map[string]string{"error": "Export format must be csv or json."})
		return
	}
	params := panelQuery{
		search:     strings.TrimSpace(query.Get("search")),
		sortColumn: query.Get("sort"),
		descending: query.Get("direction") == "desc",
		offset:     0,
		limit:      10000,
	}
	tableName, page, err := s.exportPage(r.Context(), uint32(id), params)
	if err != nil {
		writePanelError(w, err)
		return
	}
	safeName := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, tableName)
	if safeName == "" {
		safeName = "export"
	}
	if format == "json" {
		records := make([]map[string]*string, 0, len(page.Rows))
		for _, values := range page.Rows {
			rec := make(map[string]*string, len(page.Columns))
			for i, col := range page.Columns {
				if i < len(values) {
					rec[col.Name] = values[i]
				}
			}
			records = append(records, rec)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", safeName+".json"))
		w.WriteHeader(http.StatusOK)
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(records)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", safeName+".csv"))
	w.WriteHeader(http.StatusOK)
	cw := csv.NewWriter(w)
	header := make([]string, len(page.Columns))
	for i, col := range page.Columns {
		header[i] = col.Name
	}
	_ = cw.Write(header)
	for _, values := range page.Rows {
		row := make([]string, len(page.Columns))
		for i := range page.Columns {
			if i < len(values) && values[i] != nil {
				row[i] = *values[i]
			}
		}
		_ = cw.Write(row)
	}
	cw.Flush()
}

func allowedPanelHost(host, address string) bool {
	lowerHost := strings.ToLower(strings.TrimSpace(host))
	if lowerHost == strings.ToLower(address) {
		return true
	}
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if lowerHost == net.JoinHostPort("localhost", port) ||
		lowerHost == net.JoinHostPort("127.0.0.1", port) ||
		lowerHost == net.JoinHostPort("::1", port) {
		return true
	}
	if port == "80" {
		return lowerHost == "localhost" || lowerHost == "127.0.0.1" || lowerHost == "[::1]"
	}
	return false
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

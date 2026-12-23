package web

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/hortbot/hortbot/internal/confimport"
	"github.com/hortbot/hortbot/internal/db/dbsql"
	"github.com/hortbot/hortbot/internal/pkg/dbx"
	"github.com/hortbot/hortbot/internal/pkg/jsonx"
	"github.com/hortbot/hortbot/internal/web/templates"
	"github.com/jackc/pgx/v5"
	"github.com/tomwright/queryparam/v4"
	"github.com/zikaeroh/ctxlog"
	"go.uber.org/zap"
)

func (a *App) routeAdmin(r chi.Router) {
	r.Use(middleware.NoCache)
	r.Use(a.adminAuth)

	r.Route("/debug", a.routeDebug)

	r.Get("/import", a.adminImport)
	r.Post("/import", a.adminImportPost)
	r.Get("/export/{channel}", a.adminExport)
	r.Get("/stats", a.adminStats)
}

func (a *App) adminAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(a.AdminAuth) == 0 {
			a.notAuthorized(w, r, false)
			return
		}

		user, pass, ok := r.BasicAuth()
		if !ok {
			a.notAuthorized(w, r, true)
			return
		}

		expected := a.AdminAuth[user]
		if expected == "" || subtle.ConstantTimeCompare([]byte(pass), []byte(expected)) != 1 {
			a.notAuthorized(w, r, true)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func (a *App) adminExport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	channelName := chi.URLParam(r, "channel")

	config, err := confimport.ExportByName(ctx, a.Queries, strings.ToLower(channelName))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
		} else {
			ctxlog.Error(ctx, "error exporting channel", zap.Error(err))
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	query := struct {
		Pretty bool `queryparam:"pretty"`
	}{}

	if err := queryparam.Parse(r.URL.Query(), &query); err != nil {
		a.httpError(w, r, http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")

	var opts []json.Options
	if query.Pretty {
		opts = append(opts, jsontext.WithIndent("    "))
	}
	if err := json.MarshalWrite(w, config, opts...); err != nil {
		ctxlog.Error(ctx, "error encoding exported config", zap.Error(err))
	}
}

func (a *App) adminImport(w http.ResponseWriter, r *http.Request) {
	renderTempl(w, r, templates.AdminImportPage())
}

func (a *App) adminImportPost(w http.ResponseWriter, r *http.Request) {
	config := &confimport.Config{}

	if err := jsonx.DecodeSingle(r.Body, config); err != nil {
		http.Error(w, "decoding body: "+err.Error(), http.StatusBadRequest)
		return
	}

	err := dbx.Transact(r.Context(), a.DB,
		dbx.SetLocalLockTimeout(5*time.Second),
		func(ctx context.Context, tx pgx.Tx) error {
			return config.Insert(ctx, dbsql.New(tx))
		},
	)
	if err != nil {
		http.Error(w, "inserting config: "+err.Error(), http.StatusBadRequest)
		return
	}

	fmt.Fprintln(w, "Successfully inserted channel", config.Channel.ID)
}

func (a *App) adminStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	builtinStats, err := a.State.GetBuiltinUsageStats(ctx, a.Queries)
	if err != nil {
		ctxlog.Error(ctx, "error fetching builtin usage statistics", zap.Error(err))
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	fmt.Fprintln(w, "Builtin command usage:")
	writeStatsResponse(w, builtinStats)

	actionStats, err := a.State.GetActionUsageStats(ctx, a.Queries)
	if err != nil {
		ctxlog.Error(ctx, "error fetching builtin usage statistics", zap.Error(err))
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	fmt.Fprintln(w, "\nAction usage:")
	writeStatsResponse(w, actionStats)
}

func writeStatsResponse(w io.Writer, stats map[string]string) {
	type pair struct {
		key   string
		value int
	}

	pairs := make([]pair, 0, len(stats))
	for k, v := range stats {
		value, _ := strconv.Atoi(v)
		pairs = append(pairs, pair{key: k, value: value})
	}

	slices.SortFunc(pairs, func(a, b pair) int {
		if c := strings.Compare(b.key, a.key); c != 0 {
			return c
		}
		return cmp.Compare(b.value, a.value)
	})

	for _, p := range pairs {
		fmt.Fprintf(w, "%s = %d\n", p.key, p.value)
	}
}

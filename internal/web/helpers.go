package web

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/hortbot/hortbot/internal/web/templates"
	"golang.org/x/net/publicsuffix"
)

type errorPage struct {
	message string
	image   string
}

var errorPages = map[int]errorPage{
	http.StatusNotFound: {
		message: "Sorry, this page doesn't exist.",
		image:   "/static/img/notfound_800.png",
	},
	http.StatusUnauthorized: {
		message: "Nice try.",
		image:   "/static/img/forbidden_800.png",
	},
	http.StatusForbidden: {
		message: "Nice try.",
		image:   "/static/img/forbidden_800.png",
	},
	http.StatusBadRequest: {
		message: "Nice try.",
		image:   "/static/img/forbidden_800.png",
	},
}

func (a *App) httpError(w http.ResponseWriter, r *http.Request, code int) {
	e, ok := errorPages[code]
	if !ok {
		http.Error(w, http.StatusText(code), code)
		return
	}

	w.WriteHeader(code)
	renderTempl(w, r, templates.ErrorPage(e.message, e.image))
}

func (a *App) notAuthorized(w http.ResponseWriter, r *http.Request, header bool) {
	if header {
		w.Header().Add("WWW-Authenticate", `Basic realm="hortbot"`)
	}
	a.httpError(w, r, http.StatusUnauthorized)
}

func normalizeHost(host string) string {
	if host == "" {
		return host
	}

	if tld, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return tld
	}

	return host
}

func (a *App) isAllowedHost(host string) bool {
	if host == "" {
		return false
	}

	u, err := url.Parse("https://" + host)
	if err != nil || u.Host != host || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}

	hostname := host
	if addrHost, _, err := net.SplitHostPort(host); err == nil {
		hostname = addrHost
	}

	if a.Debug && (hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1") {
		return true
	}

	if a.BrandMap == nil {
		return false
	}

	_, ok := a.BrandMap[normalizeHost(hostname)]
	return ok
}

func isSafeRedirect(target string) bool {
	if target == "" {
		return true
	}
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.HasPrefix(target, `/\`) {
		return false
	}
	u, err := url.Parse(target)
	if err != nil {
		return false
	}
	return u.Scheme == "" && u.Host == ""
}

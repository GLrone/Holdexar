package plugins

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"holdexar/server-go/internal/httpx"
)

func failure(w http.ResponseWriter, e error) {
	httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"detail": e.Error()})
}
func decode(w http.ResponseWriter, r *http.Request, out any) error {
	b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, maxManifest))
	if e != nil {
		return errors.New("plugin request is too large")
	}
	return strictJSON(b, out)
}

func catalogPresentation(entries []Listing) []map[string]any {
	result := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		result = append(result, map[string]any{"manifest": entry.Manifest, "sha256": entry.SHA256, "url": entry.URL, "compatible": entry.Manifest.Validate() == nil, "trust": "unsigned", "enabled": false, "configured": false})
	}
	return result
}

func (m *Manager) status(ctx context.Context) (map[string]any, error) {
	installed, e := m.List(ctx)
	if e != nil {
		return nil, e
	}
	catalog, e := m.readCatalog(ctx)
	if e != nil {
		return nil, e
	}
	if catalog.Plugins == nil {
		catalog.Plugins = []Listing{}
	}
	var builtin any = []any{}
	if m.options.BuiltinList != nil {
		builtin, e = m.options.BuiltinList(ctx)
		if e != nil {
			return nil, e
		}
	}
	local, e := m.RescanLocal(ctx)
	if e != nil {
		return nil, e
	}
	return map[string]any{
		"installed":     installed,
		"catalog":       catalogPresentation(catalog.Plugins),
		"catalogSource": catalog.Source,
		"catalogError":  catalog.Error,
		"builtin":       builtin,
		"plugin_dir":    local.PluginDir,
		"plugins":       local.Plugins,
	}, nil
}

func (m *Manager) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/plugins", func(w http.ResponseWriter, r *http.Request) {
		value, e := m.status(r.Context())
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, value)
	})
	mux.HandleFunc("GET /api/v1/plugins/sources", func(w http.ResponseWriter, r *http.Request) {
		value, e := m.GetLocalSources(r.Context())
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, value)
	})
	mux.HandleFunc("PUT /api/v1/plugins/sources", func(w http.ResponseWriter, r *http.Request) {
		var input LocalSourcesConfig
		if e := decode(w, r, &input); e != nil {
			failure(w, e)
			return
		}
		value, e := m.SaveLocalSources(r.Context(), input)
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, value)
	})
	mux.HandleFunc("GET /api/v1/plugins/discover", func(w http.ResponseWriter, r *http.Request) {
		q := normalizeDiscoverQuery(r.URL.Query().Get("q"))
		ghFlag := strings.TrimSpace(r.URL.Query().Get("github"))
		forceGitHub := ghFlag == "1" || strings.EqualFold(ghFlag, "true")
		value, e := m.QueryCatalog(r.Context(), q)
		if e != nil {
			failure(w, e)
			return
		}
		localDisc, e := m.DiscoverLocal(r.Context(), q, forceGitHub)
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{
			"items":           catalogPresentation(value.Plugins),
			"source":          value.Source,
			"cached":          value.Cached,
			"error":           value.Error,
			"catalog_plugins": localDisc.CatalogPlugins,
			"topic_repos":     localDisc.TopicRepos,
			"errors":          localDisc.Errors,
		})
	})
	mux.HandleFunc("POST /api/v1/plugins/discover", func(w http.ResponseWriter, r *http.Request) {
		source := r.URL.Query().Get("source")
		q := r.URL.Query().Get("q")
		if r.Body != nil {
			b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, maxManifest))
			if e != nil {
				failure(w, errors.New("plugin request is too large"))
				return
			}
			if len(bytes.TrimSpace(b)) > 0 {
				var input struct {
					Source *string `json:"source"`
					Q      *string `json:"q"`
				}
				if e := strictJSON(b, &input); e != nil {
					failure(w, e)
					return
				}
				if input.Source != nil {
					source = *input.Source
				}
				if input.Q != nil {
					q = *input.Q
				}
			}
		}
		value, e := m.Discover(r.Context(), source, q)
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"items": catalogPresentation(value.Plugins), "source": value.Source, "cached": value.Cached, "error": value.Error})
	})
	mux.HandleFunc("POST /api/v1/plugins/install", func(w http.ResponseWriter, r *http.Request) {
		var input Selection
		if e := decode(w, r, &input); e != nil {
			failure(w, e)
			return
		}
		value, e := m.Install(r.Context(), input)
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, value)
	})
	mux.HandleFunc("POST /api/v1/plugins/install-local", func(w http.ResponseWriter, r *http.Request) {
		raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPackage))
		if e != nil {
			failure(w, errors.New("plugin package is too large"))
			return
		}
		value, e := m.InstallLocal(r.Context(), raw)
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, value)
	})
	mux.HandleFunc("POST /api/v1/plugins/install-remote", func(w http.ResponseWriter, r *http.Request) {
		var input RemoteInstallRequest
		if e := decode(w, r, &input); e != nil {
			failure(w, e)
			return
		}
		value, e := m.InstallRemoteLocal(r.Context(), input)
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, value)
	})
	mux.HandleFunc("POST /api/v1/plugins/install-github", func(w http.ResponseWriter, r *http.Request) {
		var input GitHubInstallRequest
		if e := decode(w, r, &input); e != nil {
			failure(w, e)
			return
		}
		value, e := m.InstallGitHubLocal(r.Context(), input.Repo)
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, value)
	})
	mux.HandleFunc("POST /api/v1/plugins/rescan", func(w http.ResponseWriter, r *http.Request) {
		value, e := m.RescanLocal(r.Context())
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, value)
	})
	// Single 5-segment PUT route avoids ServeMux ambiguity between builtin/{id} and {id}/enabled.
	mux.HandleFunc("PUT /api/v1/plugins/{first}/{second}", func(w http.ResponseWriter, r *http.Request) {
		first := r.PathValue("first")
		second := r.PathValue("second")
		if first == "builtin" {
			var input struct {
				Enabled *bool `json:"enabled"`
			}
			if e := decode(w, r, &input); e != nil {
				failure(w, e)
				return
			}
			if input.Enabled == nil || m.options.BuiltinSet == nil {
				failure(w, errors.New("built-in feature control is unavailable"))
				return
			}
			if e := m.options.BuiltinSet(r.Context(), second, *input.Enabled); e != nil {
				failure(w, e)
				return
			}
			value, e := m.status(r.Context())
			if e != nil {
				failure(w, e)
				return
			}
			httpx.WriteJSON(w, 200, value)
			return
		}
		if second == "enabled" {
			var input struct {
				Enabled *bool `json:"enabled"`
			}
			if e := decode(w, r, &input); e != nil {
				failure(w, e)
				return
			}
			if input.Enabled == nil {
				failure(w, errors.New("enabled field is required"))
				return
			}
			value, e := m.SetLocalEnabled(r.Context(), first, *input.Enabled)
			if errors.Is(e, ErrLocalPluginNotFound) {
				httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"detail": e.Error()})
				return
			}
			if e != nil {
				failure(w, e)
				return
			}
			httpx.WriteJSON(w, 200, value)
			return
		}
		httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"detail": "not found"})
	})
	mux.HandleFunc("PUT /api/v1/plugins/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Enabled *bool          `json:"enabled"`
			Config  map[string]any `json:"config"`
		}
		if e := decode(w, r, &input); e != nil {
			failure(w, e)
			return
		}
		value, e := m.Update(r.Context(), r.PathValue("id"), input.Enabled, input.Config)
		if e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, value)
	})
	mux.HandleFunc("DELETE /api/v1/plugins/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if e := m.UninstallLocal(r.Context(), id); e == nil {
			httpx.WriteJSON(w, 200, map[string]any{"deleted": id})
			return
		} else if !errors.Is(e, ErrLocalPluginNotFound) {
			failure(w, e)
			return
		}
		if e := m.Remove(r.Context(), id); e != nil {
			failure(w, e)
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"removed": true, "deleted": id})
	})
	mux.HandleFunc("POST /api/v1/plugins/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		active, e := m.Active(r.Context())
		if e != nil {
			failure(w, e)
			return
		}
		if active == nil || active.Manifest.ID != r.PathValue("id") {
			failure(w, errors.New("enable and configure this plugin before testing"))
			return
		}
		if m.options.Test == nil {
			failure(w, errors.New("notification test is unavailable"))
			return
		}
		if e = m.options.Test(r.Context(), active.Manifest.ID); e != nil {
			failure(w, errors.New("notification test failed; check its target and configuration"))
			return
		}
		httpx.WriteJSON(w, 200, map[string]bool{"ok": true})
	})
}

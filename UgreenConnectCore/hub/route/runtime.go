package route

import (
	"encoding/json"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/metacubex/mihomo/adapter/outbound"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/listener"

	"github.com/metacubex/chi"
	"github.com/metacubex/chi/render"
	"github.com/metacubex/http"
)

var (
	runtimeStartAt = time.Now()
	runtimeCfgMu   sync.RWMutex
	runtimeCfg     Config
)

type RuntimeController struct {
	Addr     string `json:"addr"`
	TLSAddr  string `json:"tlsAddr"`
	UnixAddr string `json:"unixAddr"`
	PipeAddr string `json:"pipeAddr"`
}

type RuntimeInfo struct {
	PID           int               `json:"pid"`
	StartedAt     time.Time         `json:"startedAt"`
	UptimeSeconds int64             `json:"uptimeSeconds"`
	EmbedMode     bool              `json:"embedMode"`
	Meta          bool              `json:"meta"`
	Version       string            `json:"version"`
	Controller    RuntimeController `json:"controller"`
}

func runtimeRouter() http.Handler {
	r := chi.NewRouter()
	r.Get("/", getRuntime)
	r.Get("/glx", getRuntimeGLX)
	r.Get("/route-plan", getRuntimeRoutePlan)
	r.Patch("/route-plan/groups/{id}", patchRuntimeRoutePlanGroup)
	r.Post("/glx/activate", activateRuntimeGLX)
	r.Post("/glx/close", closeRuntimeGLX)
	return r
}

func getRuntimeRoutePlan(w http.ResponseWriter, r *http.Request) {
	render.JSON(w, r, listener.UgreenConnectRoutePlanStatus())
}

func patchRuntimeRoutePlanGroup(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	var req struct {
		BaseGeneration     string   `json:"baseGeneration"`
		Generation         string   `json:"generation"`
		PlanVersion        string   `json:"planVersion"`
		DynamicPoolVersion string   `json:"dynamicPoolVersion"`
		Add                []string `json:"add"`
		Remove             []string `json:"remove"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		render.Status(r, 400)
		render.JSON(w, r, map[string]any{"error": err.Error()})
		return
	}
	parse := func(values []string) ([]netip.Prefix, error) {
		out := make([]netip.Prefix, 0, len(values))
		for _, value := range values {
			prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
			if err != nil {
				return nil, err
			}
			out = append(out, prefix.Masked())
		}
		return out, nil
	}
	add, err := parse(req.Add)
	if err != nil {
		render.Status(r, 400)
		render.JSON(w, r, map[string]any{"error": err.Error()})
		return
	}
	remove, err := parse(req.Remove)
	if err != nil {
		render.Status(r, 400)
		render.JSON(w, r, map[string]any{"error": err.Error()})
		return
	}
	if err := listener.PatchUgreenConnectRouteGroup(chi.URLParam(r, "id"), req.BaseGeneration, req.Generation, req.PlanVersion, req.DynamicPoolVersion, add, remove); err != nil {
		render.Status(r, 409)
		render.JSON(w, r, map[string]any{"error": err.Error()})
		return
	}
	render.JSON(w, r, listener.UgreenConnectRoutePlanStatus())
}

func getRuntime(w http.ResponseWriter, r *http.Request) {
	cfg := getRuntimeConfig()
	render.JSON(w, r, RuntimeInfo{
		PID:           os.Getpid(),
		StartedAt:     runtimeStartAt,
		UptimeSeconds: int64(time.Since(runtimeStartAt).Seconds()),
		EmbedMode:     embedMode,
		Meta:          C.Meta,
		Version:       C.Version,
		Controller: RuntimeController{
			Addr:     cfg.Addr,
			TLSAddr:  cfg.TLSAddr,
			UnixAddr: cfg.UnixAddr,
			PipeAddr: cfg.PipeAddr,
		},
	})
}

func getRuntimeGLX(w http.ResponseWriter, r *http.Request) {
	render.JSON(w, r, outbound.GLXRuntimeSnapshot())
}

func activateRuntimeGLX(w http.ResponseWriter, r *http.Request) {
	result := outbound.ActivateConfiguredGLXSessions()
	result["status"] = "ok"
	render.JSON(w, r, result)
}

func closeRuntimeGLX(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()

	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "manual"
	}
	result := outbound.DrainAllGLXSessions(reason, 2*time.Second)
	status := "ok"
	if !result.Drained {
		status = "error"
		render.Status(r, http.StatusServiceUnavailable)
	}
	render.JSON(w, r, map[string]any{
		"status":        status,
		"closed":        result.Closed,
		"drained":       result.Drained,
		"remaining":     result.Remaining,
		"flowL3Drained": result.FlowL3Drained,
		"flowL3Error":   result.FlowL3Error,
		"reason":        reason,
	})
}

func setRuntimeConfig(cfg *Config) {
	runtimeCfgMu.Lock()
	defer runtimeCfgMu.Unlock()
	if cfg == nil {
		runtimeCfg = Config{}
		return
	}

	runtimeCfg = *cfg
}

func getRuntimeConfig() Config {
	runtimeCfgMu.RLock()
	defer runtimeCfgMu.RUnlock()
	return runtimeCfg
}

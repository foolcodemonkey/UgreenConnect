package route

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/metacubex/mihomo/adapter/outbound"
	"github.com/metacubex/mihomo/component/resolver"
	coreDNS "github.com/metacubex/mihomo/dns"

	"github.com/metacubex/chi"
	"github.com/metacubex/chi/render"
	"github.com/metacubex/http"
	"github.com/miekg/dns"
	"github.com/samber/lo"
)

func dnsRouter() http.Handler {
	r := chi.NewRouter()
	r.Get("/query", queryDNS)
	r.Post("/resolve-protected", resolveProtectedDNS)
	return r
}

type protectedDNSRequest struct {
	Domain     string   `json:"domain"`
	QTypes     []string `json:"qtypes"`
	Upstreams  []string `json:"upstreams"`
	Proxy      string   `json:"proxy"`
	ExitCode   string   `json:"exitCode"`
	ExitSN     string   `json:"exitSN"`
	Generation uint64   `json:"generation"`
}

type protectedRouteEvidence struct {
	ExitCode   string
	ExitSN     string
	Generation uint64
	RouteExt   uint8
	RouteLabel uint32
	NEL        string
	Source     string
	UpdatedAt  time.Time
}

type protectedDNSResponse struct {
	Answers      []coreDNS.ProtectedAnswer `json:"answers"`
	UpstreamUsed string                    `json:"upstreamUsed"`
	Proxy        string                    `json:"proxy"`
	ExitCode     string                    `json:"exitCode"`
	ExitSN       string                    `json:"exitSN"`
	Generation   uint64                    `json:"generation"`
	RouteExt     uint8                     `json:"routeExt"`
	RouteLabel   uint32                    `json:"routeLabel"`
	NEL          string                    `json:"nel"`
	QueryPath    string                    `json:"queryPath"`
}

var exchangeProtectedDNS = coreDNS.ExchangeProtected

var lookupProtectedRouteEvidence = func(exitSN string, generation uint64) (protectedRouteEvidence, bool) {
	evidence, ok := outbound.LastGLXRouteEvidence(exitSN, generation)
	if !ok {
		return protectedRouteEvidence{}, false
	}
	return protectedRouteEvidence{
		ExitCode: evidence.ExitCode, ExitSN: evidence.ExitSN, Generation: evidence.Generation,
		RouteExt: evidence.RouteExt, RouteLabel: evidence.RouteLabel, NEL: evidence.NEL, Source: evidence.Source, UpdatedAt: evidence.UpdatedAt,
	}, true
}

func resolveProtectedDNS(w http.ResponseWriter, r *http.Request) {
	var req protectedDNSRequest
	if err := render.DecodeJSON(r.Body, &req); err != nil {
		render.Status(r, http.StatusBadRequest)
		render.JSON(w, r, newError("invalid protected DNS request: "+err.Error()))
		return
	}
	req.Domain = strings.TrimSpace(req.Domain)
	req.Proxy = strings.TrimSpace(req.Proxy)
	req.ExitCode = strings.TrimSpace(req.ExitCode)
	req.ExitSN = strings.TrimSpace(req.ExitSN)
	if req.Domain == "" || req.Proxy == "" || req.ExitCode == "" || req.ExitSN == "" || req.Generation == 0 || len(req.Upstreams) == 0 {
		render.Status(r, http.StatusBadRequest)
		render.JSON(w, r, newError("protected DNS requires domain, upstreams, proxy, exitCode, exitSN and generation"))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), resolver.DefaultDNSTimeout)
	defer cancel()
	var lastErr error
	for _, upstream := range req.Upstreams {
		upstream = strings.TrimSpace(upstream)
		if upstream == "" {
			continue
		}
		answers, err := exchangeProtectedDNS(ctx, req.Domain, req.QTypes, upstream, req.Proxy)
		if err != nil {
			lastErr = err
			continue
		}
		evidence, ok := lookupProtectedRouteEvidence(req.ExitSN, req.Generation)
		if !ok || !strings.EqualFold(evidence.ExitCode, req.ExitCode) || evidence.ExitSN != req.ExitSN || evidence.Generation != req.Generation ||
			(evidence.RouteExt == 0 && evidence.RouteLabel == 0) || evidence.UpdatedAt.IsZero() || time.Since(evidence.UpdatedAt) > 30*time.Second {
			lastErr = fmt.Errorf("protected DNS route evidence unavailable for exitSN=%s generation=%d", req.ExitSN, req.Generation)
			continue
		}
		queryPath := protectedDNSQueryPath(evidence)
		render.JSON(w, r, protectedDNSResponse{
			Answers: answers, UpstreamUsed: upstream, Proxy: req.Proxy,
			ExitCode: evidence.ExitCode, ExitSN: evidence.ExitSN, Generation: evidence.Generation,
			RouteExt: evidence.RouteExt, RouteLabel: evidence.RouteLabel, NEL: evidence.NEL,
			QueryPath: queryPath,
		})
		return
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no usable protected DNS upstreams")
	}
	render.Status(r, http.StatusBadGateway)
	render.JSON(w, r, newError(lastErr.Error()))
}

func protectedDNSQueryPath(evidence protectedRouteEvidence) string {
	if strings.EqualFold(strings.TrimSpace(evidence.Source), "flow-l3-pinned") {
		return "core/glx/flow_l3"
	}
	return "core/glx/raw_ip"
}

func queryDNS(w http.ResponseWriter, r *http.Request) {
	if resolver.DefaultResolver == nil {
		render.Status(r, http.StatusInternalServerError)
		render.JSON(w, r, newError("DNS section is disabled"))
		return
	}

	name := r.URL.Query().Get("name")
	qTypeStr, _ := lo.Coalesce(r.URL.Query().Get("type"), "A")

	qType, exist := dns.StringToType[qTypeStr]
	if !exist {
		render.Status(r, http.StatusBadRequest)
		render.JSON(w, r, newError("invalid query type"))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), resolver.DefaultDNSTimeout)
	defer cancel()

	msg := dns.Msg{}
	msg.SetQuestion(dns.Fqdn(name), qType)
	resp, err := resolver.DefaultResolver.ExchangeContext(ctx, &msg)
	if err != nil {
		render.Status(r, http.StatusInternalServerError)
		render.JSON(w, r, newError(err.Error()))
		return
	}

	responseData := render.M{
		"Status":   resp.Rcode,
		"Question": resp.Question,
		"TC":       resp.Truncated,
		"RD":       resp.RecursionDesired,
		"RA":       resp.RecursionAvailable,
		"AD":       resp.AuthenticatedData,
		"CD":       resp.CheckingDisabled,
	}

	rr2Json := func(rr dns.RR, _ int) render.M {
		header := rr.Header()
		return render.M{
			"name": header.Name,
			"type": header.Rrtype,
			"TTL":  header.Ttl,
			"data": lo.Substring(rr.String(), len(header.String()), math.MaxUint),
		}
	}

	if len(resp.Answer) > 0 {
		responseData["Answer"] = lo.Map(resp.Answer, rr2Json)
	}
	if len(resp.Ns) > 0 {
		responseData["Authority"] = lo.Map(resp.Ns, rr2Json)
	}
	if len(resp.Extra) > 0 {
		responseData["Additional"] = lo.Map(resp.Extra, rr2Json)
	}

	render.JSON(w, r, responseData)
}

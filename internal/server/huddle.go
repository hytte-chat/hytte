package server

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"hyttechat.com/hytte/internal/turn"
	"hyttechat.com/hytte/internal/ws"
)

const defaultSTUNURL = "stun:stun.cloudflare.com:3478"

// HuddleConfig controls STUN/TURN NAT traversal for WebRTC audio/video huddles.
type HuddleConfig struct {
	STUNURLs     []string // Explicit STUN URLs; ["none"] disables public STUN
	TURNURL      string   // External TURN URL(s), comma-separated
	TURNSecret   string   // Shared HMAC secret for time-limited TURN REST credentials
	TURNUser     string   // Static TURN username (used when TURNSecret is empty)
	TURNPass     string   // Static TURN password (used when TURNSecret is empty)
	TURNEnable   bool     // Start the embedded pure-Go STUN/TURN server
	TURNPort     int      // Embedded TURN listen port (default 3478)
	TURNPublicIP string   // Public IP advertised by the embedded TURN server
	TURNBind     string   // Embedded TURN listen address (default: --bind)
	TURNRealm    string   // Embedded TURN realm (default --domain or "hytte")
	TURNMinPort  int      // Optional UDP relay port range minimum
	TURNMaxPort  int      // Optional UDP relay port range maximum
}

// ICEServer matches the W3C RTCIceServer JSON shape consumed by browsers.
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

type huddleICEResponse struct {
	Enabled         bool        `json:"enabled"`
	MaxParticipants int         `json:"maxParticipants"`
	ICEServers      []ICEServer `json:"iceServers"`
}

type huddleHandlers struct {
	auth         *authHandlers
	cfg          HuddleConfig
	domain       string
	embeddedTURN *turn.Server
}

func huddleRoutes(mux *http.ServeMux, h *huddleHandlers) {
	mux.HandleFunc("GET /chat/huddle/ice", h.auth.requireAuth(h.auth.requireMFASetUp(h.iceConfig), false))
}

func (h *huddleHandlers) iceConfig(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFrom(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if s.IsBot {
		jsonError(w, http.StatusForbidden, "bots cannot join huddles")
		return
	}
	// Each answer mints fresh TURN credentials: cap how many a user can
	// collect (M-3). Joining a huddle needs one.
	if !h.auth.limiter.allow(fmt.Sprintf("huddle-ice:%d", s.ID), 10, 10) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "too many requests — try again shortly")
		return
	}

	servers := h.buildICEServers(s.Username, r.Host)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(huddleICEResponse{
		Enabled:         true,
		MaxParticipants: ws.MaxHuddlePeers,
		ICEServers:      servers,
	})
}

func (h *huddleHandlers) buildICEServers(username, reqHost string) []ICEServer {
	var out []ICEServer

	// 1. STUN servers (explicit list, or default Cloudflare STUN unless disabled
	//    or served by our own embedded STUN/TURN server).
	stunDisabled := len(h.cfg.STUNURLs) == 1 && isDisabledToken(h.cfg.STUNURLs[0])
	if !stunDisabled {
		var stunList []string
		for _, raw := range h.cfg.STUNURLs {
			if u := normalizeICEURL(raw); u != "" {
				stunList = append(stunList, u)
			}
		}
		if len(stunList) == 0 && h.embeddedTURN == nil {
			stunList = []string{defaultSTUNURL}
		}
		if len(stunList) > 0 {
			out = append(out, ICEServer{URLs: stunList})
		}
	}

	// 2. External TURN server(s) (e.g. Coturn).
	if raw := strings.TrimSpace(h.cfg.TURNURL); raw != "" {
		var turnURLs []string
		for _, part := range strings.Split(raw, ",") {
			if u := normalizeICEURL(part); u != "" {
				turnURLs = append(turnURLs, u)
			}
		}
		if len(turnURLs) > 0 {
			entry := ICEServer{URLs: turnURLs}
			if sec := strings.TrimSpace(h.cfg.TURNSecret); sec != "" {
				entry.Username, entry.Credential = turn.GenerateCredential(sec, username, turn.DefaultCredentialTTL)
			} else if h.cfg.TURNUser != "" || h.cfg.TURNPass != "" {
				entry.Username = h.cfg.TURNUser
				entry.Credential = h.cfg.TURNPass
			}
			out = append(out, entry)
		}
	}

	// 3. Embedded single-binary STUN/TURN relay (Stage 6b).
	if h.embeddedTURN != nil {
		host := strings.TrimSpace(h.domain)
		if host == "" && h.embeddedTURN.PublicIP() != nil {
			host = h.embeddedTURN.PublicIP().String()
		}
		if host == "" {
			host = hostOnly(reqHost)
		}
		if host != "" {
			hp := net.JoinHostPort(host, strconv.Itoa(h.embeddedTURN.Port()))
			if !stunDisabled {
				out = append(out, ICEServer{URLs: []string{"stun:" + hp}})
			}
			u, p := turn.GenerateCredential(h.embeddedTURN.Secret(), username, turn.DefaultCredentialTTL)
			out = append(out, ICEServer{
				URLs: []string{
					"turn:" + hp + "?transport=udp",
					"turn:" + hp + "?transport=tcp",
				},
				Username:   u,
				Credential: p,
			})
		}
	}

	if out == nil {
		out = []ICEServer{}
	}
	return out
}

func isDisabledToken(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "none", "off", "false", "disabled":
		return true
	default:
		return false
	}
}

func normalizeICEURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" || isDisabledToken(u) {
		return ""
	}
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "stun:") || strings.HasPrefix(lower, "stuns:") ||
		strings.HasPrefix(lower, "turn:") || strings.HasPrefix(lower, "turns:") {
		return u
	}
	return ""
}

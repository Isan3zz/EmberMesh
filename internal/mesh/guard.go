package mesh

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"embermesh/internal/quota"
)

// WhoIsClient abstracts local.Client.WhoIs so AuthMiddleware can be unit tested cleanly.
type WhoIsClient interface {
	WhoIs(ctx context.Context, remoteAddr string) (*apitype.WhoIsResponse, error)
}

type CallerIdentity struct {
	NodeID    string
	NodeName  string
	LoginName string
	IsPartner bool
}

type callerContextKey struct{}

func WithCallerIdentity(ctx context.Context, id CallerIdentity) context.Context {
	return context.WithValue(ctx, callerContextKey{}, id)
}

func CallerIdentityFromContext(ctx context.Context) (CallerIdentity, bool) {
	if ctx == nil {
		return CallerIdentity{}, false
	}
	id, ok := ctx.Value(callerContextKey{}).(CallerIdentity)
	return id, ok
}

// Guard enforces Tailscale WhoIs identity verification, peer blocklisting,
// personal-tailnet passwordless trust, and partner HMAC-SHA256 pairing verification.
type Guard struct {
	whoIs WhoIsClient
	nowFn func() time.Time

	mu            sync.RWMutex
	selfUserID    tailcfg.UserID
	pairingSecret string
	blocked       map[string]struct{}
}

func NewGuard(whoIs WhoIsClient, selfUserID tailcfg.UserID, pairingSecret string, blockedIDs []string) *Guard {
	g := &Guard{
		whoIs:         whoIs,
		nowFn:         time.Now,
		selfUserID:    selfUserID,
		pairingSecret: strings.TrimSpace(pairingSecret),
		blocked:       make(map[string]struct{}, len(blockedIDs)),
	}
	for _, id := range blockedIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			g.blocked[trimmed] = struct{}{}
		}
	}
	return g
}

func (g *Guard) SetSelfUserID(id tailcfg.UserID) {
	g.mu.Lock()
	g.selfUserID = id
	g.mu.Unlock()
}

func (g *Guard) UpdatePolicy(pairingSecret string, blockedIDs []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pairingSecret = strings.TrimSpace(pairingSecret)
	g.blocked = make(map[string]struct{}, len(blockedIDs))
	for _, id := range blockedIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			g.blocked[trimmed] = struct{}{}
		}
	}
}

func (g *Guard) isBlocked(ids ...string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			if _, ok := g.blocked[trimmed]; ok {
				return true
			}
		}
	}
	return false
}

func (g *Guard) AuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g == nil || g.whoIs == nil {
			http.Error(w, "mesh auth guard unavailable", http.StatusServiceUnavailable)
			return
		}
		who, err := g.whoIs.WhoIs(r.Context(), r.RemoteAddr)
		if err != nil || who == nil || who.Node == nil || who.UserProfile == nil {
			http.Error(w, "unauthorized peer", http.StatusForbidden)
			return
		}

		callerNodeID := string(who.Node.StableID)
		callerName := strings.TrimSuffix(strings.TrimSpace(who.Node.ComputedName), ".")
		if callerName == "" {
			callerName = strings.TrimSuffix(strings.TrimSpace(who.Node.Name), ".")
		}
		callerLogin := strings.TrimSpace(who.UserProfile.LoginName)

		// 1. Blocklist check (revoke individual partner device at any time).
		if g.isBlocked(callerNodeID, callerName) {
			w.Header().Set(HeaderRejectReason, quota.RejectCallerBlocked)
			http.Error(w, "caller blocked", http.StatusForbidden)
			return
		}

		g.mu.RLock()
		selfUID := g.selfUserID
		secret := g.pairingSecret
		g.mu.RUnlock()

		// 2. Same personal Tailscale account (non-tagged device): passwordless mutual trust.
		isOwnPersonalDevice := !who.Node.IsTagged() && selfUID != 0 && who.UserProfile.ID == selfUID
		if !isOwnPersonalDevice {
			// 3. Shared partner device or tagged key: enforce HMAC-SHA256 pairing secret.
			now := time.Now()
			if g.nowFn != nil {
				now = g.nowFn()
			}
			if err := VerifyRequest(r, secret, now); err != nil {
				w.Header().Set(HeaderRejectReason, "invalid_pairing_signature")
				http.Error(w, "invalid pairing signature", http.StatusUnauthorized)
				return
			}
		}

		ctx := WithCallerIdentity(r.Context(), CallerIdentity{
			NodeID:    callerNodeID,
			NodeName:  callerName,
			LoginName: callerLogin,
			IsPartner: !isOwnPersonalDevice,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

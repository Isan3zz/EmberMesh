package mesh

import (
	"context"
	"net/http"
	"strings"
	"sync"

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

// Guard enforces Tailscale WireGuard WhoIs identity verification and per-node blocklisting.
// Any peer authenticated by WhoIs over the tsnet listener (either own personal Tailscale device
// or a peer shared via Tailscale Node Sharing) is admitted unless explicitly blocklisted.
type Guard struct {
	whoIs WhoIsClient

	mu                sync.RWMutex
	selfUserID        tailcfg.UserID
	resolveSelfUserID func(context.Context) tailcfg.UserID
	blocked           map[string]struct{}
}

func NewGuard(whoIs WhoIsClient, selfUserID tailcfg.UserID, blockedIDs []string) *Guard {
	g := &Guard{
		whoIs:      whoIs,
		selfUserID: selfUserID,
		blocked:    make(map[string]struct{}, len(blockedIDs)),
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

// SetSelfUserResolver configures an optional lazy resolver invoked when selfUserID is still 0
// on an incoming request before startup identity sync completes.
func (g *Guard) SetSelfUserResolver(fn func(context.Context) tailcfg.UserID) {
	g.mu.Lock()
	g.resolveSelfUserID = fn
	g.mu.Unlock()
}

func (g *Guard) UpdatePolicy(blockedIDs []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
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

		// 1. Blocklist check (revoke individual device at any time).
		if g.isBlocked(callerNodeID, callerName) {
			w.Header().Set(HeaderRejectReason, quota.RejectCallerBlocked)
			http.Error(w, "caller blocked", http.StatusForbidden)
			return
		}

		g.mu.RLock()
		selfUID := g.selfUserID
		resolver := g.resolveSelfUserID
		g.mu.RUnlock()

		if selfUID == 0 && resolver != nil {
			if resolved := resolver(r.Context()); resolved != 0 {
				g.SetSelfUserID(resolved)
				selfUID = resolved
			}
		}

		// 2. Classify caller: same personal Tailscale account (non-tagged) vs shared partner/tagged peer.
		// WireGuard + Tailscale WhoIs already cryptographically authenticates both.
		// Only classify as own personal device when selfUID != 0 matches; fail closed to IsPartner=true otherwise.
		isOwnPersonalDevice := !who.Node.IsTagged() && selfUID != 0 && who.UserProfile.ID == selfUID

		ctx := WithCallerIdentity(r.Context(), CallerIdentity{
			NodeID:    callerNodeID,
			NodeName:  callerName,
			LoginName: callerLogin,
			IsPartner: !isOwnPersonalDevice,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

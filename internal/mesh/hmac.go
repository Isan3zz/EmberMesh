package mesh

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	HeaderSourceNode       = "X-EM-Source-Node"
	HeaderTimestamp        = "X-EM-Timestamp"
	HeaderSignature        = "X-EM-Signature"
	HeaderTargetProvider   = "X-EM-Target-Provider"
	HeaderRejectReason     = "X-EM-Reject-Reason"
	HeaderServedProvider   = "X-EM-Served-Provider"
	HeaderPrimaryRemaining = "X-EM-Primary-Remaining"
	HeaderPrimaryReset     = "X-EM-Primary-Reset"

	hmacMaxClockSkew = 60 * time.Second
)

var (
	ErrMissingPairingSecret = errors.New("pairing secret not configured on host")
	ErrMissingSignature     = errors.New("missing X-EM-Timestamp or X-EM-Signature")
	ErrTimestampSkew        = errors.New("timestamp outside replay window")
	ErrInvalidSignature     = errors.New("invalid pairing signature")
)

func computeHMAC(secret, ts, method, path string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	mac.Write([]byte("\n"))
	mac.Write([]byte(path))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignRequest attaches EmberMesh source identity and optional HMAC-SHA256 pairing headers.
func SignRequest(req *http.Request, pairingSecret, sourceNode string, now time.Time) {
	if req == nil {
		return
	}
	if src := strings.TrimSpace(sourceNode); src != "" {
		req.Header.Set(HeaderSourceNode, src)
	}
	secret := strings.TrimSpace(pairingSecret)
	if secret == "" {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	sig := computeHMAC(secret, ts, req.Method, req.URL.Path)
	req.Header.Set(HeaderTimestamp, ts)
	req.Header.Set(HeaderSignature, sig)
}

// VerifyRequest validates the ±60s replay window and HMAC-SHA256 signature for partner peers.
func VerifyRequest(r *http.Request, pairingSecret string, now time.Time) error {
	secret := strings.TrimSpace(pairingSecret)
	if secret == "" {
		return ErrMissingPairingSecret
	}
	if r == nil {
		return ErrMissingSignature
	}
	tsStr := strings.TrimSpace(r.Header.Get(HeaderTimestamp))
	sigHex := strings.TrimSpace(r.Header.Get(HeaderSignature))
	if tsStr == "" || sigHex == "" {
		return ErrMissingSignature
	}
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrTimestampSkew, err)
	}
	if now.IsZero() {
		now = time.Now()
	}
	skew := now.Sub(time.Unix(tsUnix, 0))
	if skew < -hmacMaxClockSkew || skew > hmacMaxClockSkew {
		return ErrTimestampSkew
	}

	expectedHex := computeHMAC(secret, tsStr, r.Method, r.URL.Path)
	expectedBytes, err1 := hex.DecodeString(expectedHex)
	gotBytes, err2 := hex.DecodeString(sigHex)
	if err1 != nil || err2 != nil || !hmac.Equal(expectedBytes, gotBytes) {
		return ErrInvalidSignature
	}
	return nil
}

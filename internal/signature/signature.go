// Package signature verifies the request signatures that GitHub and Slack send with their webhooks.
package signature

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SlackMaxAge is how old a Slack request timestamp may be before the request is rejected as a replay.
const SlackMaxAge = 5 * time.Minute

// VerifyGitHub checks the X-Hub-Signature-256 header ("sha256=<hex>") against the body.
func VerifyGitHub(secret string, body []byte, header string) error {
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return errors.New("missing or malformed X-Hub-Signature-256")
	}
	return compare(sign(secret, body), got)
}

// VerifySlack checks the X-Slack-Signature header ("v0=<hex>") over "v0:<timestamp>:<body>",
// and rejects timestamps more than SlackMaxAge away from now.
func VerifySlack(secret string, body []byte, timestamp, header string, now time.Time) error {
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return errors.New("missing or malformed X-Slack-Request-Timestamp")
	}
	if age := now.Sub(time.Unix(ts, 0)); age > SlackMaxAge || age < -SlackMaxAge {
		return fmt.Errorf("stale X-Slack-Request-Timestamp: %s old", age)
	}
	got, ok := strings.CutPrefix(header, "v0=")
	if !ok {
		return errors.New("missing or malformed X-Slack-Signature")
	}
	base := append([]byte("v0:"+timestamp+":"), body...)
	return compare(sign(secret, base), got)
}

func sign(secret string, msg []byte) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(msg)
	return mac.Sum(nil)
}

func compare(want []byte, gotHex string) error {
	got, err := hex.DecodeString(gotHex)
	if err != nil || !hmac.Equal(want, got) {
		return errors.New("signature mismatch")
	}
	return nil
}

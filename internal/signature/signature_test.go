package signature

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"
	"time"
)

const secret = "s3cret"

func hexMAC(msg string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyGitHub(t *testing.T) {
	body := []byte(`{"action":"opened"}`)
	valid := "sha256=" + hexMAC(string(body))

	tests := []struct {
		name    string
		body    []byte
		header  string
		wantErr bool
	}{
		{"valid", body, valid, false},
		{"missing header", body, "", true},
		{"sha1 only", body, "sha1=" + hexMAC(string(body)), true},
		{"not hex", body, "sha256=zz", true},
		{"wrong secret", body, "sha256=" + hex.EncodeToString(make([]byte, 32)), true},
		{"tampered body", []byte(`{"action":"closed"}`), valid, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := VerifyGitHub(secret, tt.body, tt.header)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestVerifySlack(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	ts := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"type":"event_callback"}`)
	valid := "v0=" + hexMAC("v0:"+ts+":"+string(body))
	old := strconv.FormatInt(now.Add(-SlackMaxAge-time.Second).Unix(), 10)

	tests := []struct {
		name    string
		body    []byte
		ts      string
		header  string
		wantErr bool
	}{
		{"valid", body, ts, valid, false},
		{"missing signature", body, ts, "", true},
		{"missing timestamp", body, "", valid, true},
		{"stale timestamp", body, old, "v0=" + hexMAC("v0:"+old+":"+string(body)), true},
		{"timestamp changed", body, strconv.FormatInt(now.Unix()+1, 10), valid, true},
		{"tampered body", []byte(`{"type":"url_verification"}`), ts, valid, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := VerifySlack(secret, tt.body, tt.ts, tt.header, now)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

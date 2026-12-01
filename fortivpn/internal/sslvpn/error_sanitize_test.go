package sslvpn

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestSanitizeErrorURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "empty",
			in:   "",
			want: "",
		},
		{
			name: "strips_query_fragment_and_userinfo",
			in:   "https://alice:secret@vpn.example.com:443/remote/saml/auth_id?id=audit-saml#frag",
			want: "https://vpn.example.com:443/remote/saml/auth_id",
		},
		{
			name: "malformed_url_strips_query_and_userinfo",
			in:   "https://alice:secret@vpn.example.com:443/remote/saml/auth_id\x7f?id=audit-saml#frag",
			want: "https://vpn.example.com:443/remote/saml/auth_id\x7f",
		},
		{
			name: "malformed_url_without_path",
			in:   "https://alice:secret@bad host?id=audit-saml",
			want: "https://bad host",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeErrorURL(tc.in)
			if got != tc.want {
				t.Fatalf("sanitizeErrorURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSanitizeTransportErrorNestedURLError(t *testing.T) {
	if sanitizeTransportError(nil) != nil {
		t.Fatal("expected nil for nil error")
	}

	leaf := errors.New("connection reset")
	err := &url.Error{
		Op:  "Get",
		URL: "https://vpn.example.com:443/remote/saml/auth_id?id=audit-outer",
		Err: &url.Error{
			Op:  "parse",
			URL: "https://alice:secret@vpn.example.com:443/remote/saml/auth_id?id=audit-inner",
			Err: leaf,
		},
	}

	got := sanitizeTransportError(err)
	if !errors.Is(got, leaf) {
		t.Fatalf("expected underlying error to remain unwrap-reachable: %v", got)
	}
	for cur := got; cur != nil; cur = errors.Unwrap(cur) {
		msg := cur.Error()
		if strings.Contains(msg, "audit-") || strings.Contains(msg, "secret") || strings.Contains(msg, "?id=") {
			t.Fatalf("sensitive URL component survived sanitization: %q", msg)
		}
	}
}

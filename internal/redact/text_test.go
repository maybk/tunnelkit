package redact

import (
	"strings"
	"testing"
)

func TestTextRedactsCredentialFormatsAndIsIdempotent(t *testing.T) {
	for _, input := range []string{
		`password="audit secret" host=vpn.example.com`,
		`{"credential":"audit secret","host":"vpn.example.com"}`,
		`password="audit \"quoted\" secret" token=audit-token`,
		"password=\"audit first\naudit second\"\nhost=vpn.example.com",
		"{\"password\":\n\"audit-multiline-json\"}",
		`{"token":["audit-one","audit-two"]}`,
		`{"secret":{"nested":"audit-value"}}`,
		`SVPNCOOKIE=audit-cookie; Path=/`,
		`Authorization: Bearer audit-token`,
		`Cookie: first=audit-one; second=audit-two`,
		`password="audit unterminated`,
		`proxy=https://audit-user:audit-pass@vpn.example.com:443/remote/login`,
		`header value Bearer audit.jwt%3Dtoken failed`,
		`header value Basic YXVkaXQ6c2VjcmV0 rejected`,
		`Get "https://vpn.example.com:443/remote/saml/auth_id?id=audit-saml-id": EOF`,
		`Get "https://vpn.example.com:443/remote/saml/auth_id?redir=1&id=audit-saml-id&lang=en": EOF`,
		`error="Get \"https://vpn.example.com:443/remote/saml/auth_id?id=audit-saml-id\": EOF"`,
		`failed (https://vpn.example.com/remote/saml/auth_id?id=audit-1&id=audit-2), retrying`,
		`[https://vpn.example.com/remote/saml/auth_id?id=audit-bracket]`,
	} {
		output := Text(input)
		if strings.Contains(output, "audit") || strings.Contains(output, "YXVkaXQ") {
			t.Errorf("synthetic credential survived redaction: in=%q out=%q", input, output)
		}
		if Text(output) != output {
			t.Errorf("redaction was not idempotent: out=%q second=%q", output, Text(output))
		}
	}
	if got := Text(`failed (https://vpn.example.com/remote/saml/auth_id?id=audit-1), retrying`); got != `failed (https://vpn.example.com/remote/saml/auth_id?id=[REDACTED]), retrying` {
		t.Errorf("unexpected punctuation handling for SAML URL: %q", got)
	}
	if got := Text(`[https://vpn.example.com/remote/saml/auth_id?id=audit-bracket]`); got != `[https://vpn.example.com/remote/saml/auth_id?id=[REDACTED]]` {
		t.Errorf("unexpected bracket handling for SAML URL: %q", got)
	}
	if got := Text(`password="audit secret" host=vpn.example.com`); !strings.Contains(got, "host=vpn.example.com") {
		t.Error("diagnostic fields were removed")
	}
	if got := Text(`profileId=prof-1 reqid=req-2 pid=1234 id=diag-3`); got != `profileId=prof-1 reqid=req-2 pid=1234 id=diag-3` {
		t.Errorf("ordinary diagnostic identifiers were over-redacted: %q", got)
	}
	if got := Text(`Basic auth failed on vpn.example.com`); got != `Basic auth failed on vpn.example.com` {
		t.Errorf("ordinary English phrase was over-redacted: %q", got)
	}
	if got := Text(`https://alice:secret@vpn.example.com:443/remote`); got != `https://[REDACTED]@vpn.example.com:443/remote` {
		t.Errorf("unexpected URI redaction: %q", got)
	}
}

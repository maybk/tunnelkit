package storage

import (
	"encoding/json/v2"
	"errors"
	"testing"
)

func TestDocumentVersionBelongsToItsOwner(t *testing.T) {
	raw, err := MarshalDocument(2, []string{"value"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeDocument(raw, 1); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("DecodeDocument(wrong version) err = %v, want ErrUnsupportedVersion", err)
	}
	payload, err := DecodeDocument(raw, 2)
	if err != nil {
		t.Fatal("current version failed", err)
	}
	var got []string
	if err := json.Unmarshal(payload, &got); err != nil || len(got) != 1 || got[0] != "value" {
		t.Fatal("payload changed", err)
	}
}

func TestDocumentRejectsUnversionedAndMalformedEnvelopes(t *testing.T) {
	for _, raw := range []string{
		`[]`,
		`{"profile-id":{"nonce":"synthetic","ciphertext":"synthetic"}}`,
		`{"schemaVersion":0,"data":[]}`,
		`{"schemaVersion":null,"data":[]}`,
		`{"schemaVersion":1}`,
		`{"schemaVersion":1,"data":null}`,
		`{"schemaVersion":1,"data":[],"extra":true}`,
	} {
		if _, err := DecodeDocument([]byte(raw), 1); err == nil {
			t.Fatalf("invalid document %s accepted", raw)
		}
	}
}

func TestDocumentWriterRejectsMissingPayload(t *testing.T) {
	for _, value := range []any{nil, ([]string)(nil), (map[string]string)(nil)} {
		if _, err := MarshalDocument(1, value); err == nil {
			t.Fatal("writer produced a document the reader cannot load")
		}
	}
}

func TestStripUTF8BOMAndDecodeDocumentWithBOM(t *testing.T) {
	bom := []byte{0xEF, 0xBB, 0xBF}
	if got := string(StripUTF8BOM(append(append([]byte(nil), bom...), []byte("hello")...))); got != "hello" {
		t.Fatalf("StripUTF8BOM = %q, want %q", got, "hello")
	}

	versioned, err := MarshalDocument(1, map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := DecodeDocument(append(append([]byte(nil), bom...), versioned...), 1)
	if err != nil {
		t.Fatalf("DecodeDocument with BOM failed: %v", err)
	}
	var got map[string]string
	if err := json.Unmarshal(payload, &got); err != nil || got["k"] != "v" {
		t.Fatalf("unexpected decoded payload: %v, err=%v", got, err)
	}

	unversioned := append(append([]byte(nil), bom...), []byte(`["item"]`)...)
	if _, err := DecodeDocument(unversioned, 1); err == nil {
		t.Fatal("expected unversioned BOM payload to be rejected")
	}
}

package services

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
)

// A mail client must read back both parts, the encoded subject and the extra
// headers from what alternativeMessage writes.
func TestAlternativeMessage_ClientReadsBothPartsAndHeaders(t *testing.T) {
	html := "<p>" + strings.Repeat("Défi ", 40) + "</p>"
	raw := alternativeMessage("Labinux <noreply@example.com>", "learner@example.com", "Défi #2 : Plus personne",
		html, "Défi #2", map[string]string{"List-Unsubscribe": "<https://app.example.com/challenges/unsubscribe?t=x>"}, "b0undary")

	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != "Défi #2 : Plus personne" {
		t.Fatalf("subject %q, %v", subject, err)
	}
	if msg.Header.Get("List-Unsubscribe") != "<https://app.example.com/challenges/unsubscribe?t=x>" {
		t.Fatalf("List-Unsubscribe %q", msg.Header.Get("List-Unsubscribe"))
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	reader := multipart.NewReader(msg.Body, params["boundary"])
	var bodies []string
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, part.Header.Get("Content-Type")+"|"+string(decoded))
	}
	want := []string{"text/plain; charset=UTF-8|Défi #2", "text/html; charset=UTF-8|" + html}
	if len(bodies) != 2 || bodies[0] != want[0] || bodies[1] != want[1] {
		t.Fatalf("parts %q", bodies)
	}
}

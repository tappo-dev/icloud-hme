package mail

import (
	"encoding/base64"
	stdmail "net/mail"
	"strings"
	"testing"
)

func TestSanitizePreviewRemovesInvisibleHTMLBlocks(t *testing.T) {
	raw := `<html><head><style>@font-face { font-family: Söhne; } body { color: red; }</style></head><body><p>验证码：123456</p><script>alert(1)</script></body></html>`
	if got := sanitizePreview(raw); got != "验证码：123456" {
		t.Fatalf("sanitizePreview() = %q, want readable body", got)
	}
}

func TestSanitizePreviewDropsCSSOnlyContent(t *testing.T) {
	raw := `@font-face { font-family: Söhne; } .ExternalClass { line-height: 100%; } #bodyTable { width: 560px; } body { font-family: Helvetica, Arial, sans-serif; }`
	if got := sanitizePreview(raw); got != "" {
		t.Fatalf("sanitizePreview() = %q, want empty CSS preview", got)
	}
}

func TestSanitizePreviewRemovesCSSPrefixAndKeepsBody(t *testing.T) {
	raw := `@font-face { font-family: Söhne; } .ExternalClass { line-height: 100%; } 正文内容`
	if got := sanitizePreview(raw); got != "正文内容" {
		t.Fatalf("sanitizePreview() = %q, want body text", got)
	}
}

func TestSanitizePreviewKeepsNormalText(t *testing.T) {
	raw := `订单号：A-123; 请在 10:00 前完成验证。`
	if got := sanitizePreview(raw); got != raw {
		t.Fatalf("sanitizePreview() = %q, want %q", got, raw)
	}
}

func TestReadBodyDecodesMultipartBase64AndHTMLFallback(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("您的验证码是：654321"))
	rawPlain := strings.Join([]string{
		"Content-Type: multipart/alternative; boundary=bnd123",
		"",
		"--bnd123",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: base64",
		"",
		encoded,
		"--bnd123",
		"Content-Type: text/html; charset=UTF-8",
		"",
		"<html><body><p>HTML 654321</p></body></html>",
		"--bnd123--",
		"",
	}, "\r\n")
	msg, err := stdmail.ReadMessage(strings.NewReader(rawPlain))
	if err != nil {
		t.Fatal(err)
	}
	body, err := readBody(msg)
	if err != nil || body != "您的验证码是：654321" {
		t.Fatalf("readBody(multipart plain) = %q, %v", body, err)
	}

	rawHTMLOnly := strings.Join([]string{
		"Content-Type: multipart/mixed; boundary=mix456",
		"",
		"--mix456",
		"Content-Type: text/html; charset=UTF-8",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"<html><head><style>body{margin:0}</style></head><body><p>Code: <b>778899</b></p></body></html>",
		"--mix456",
		"Content-Type: text/plain; name=note.txt",
		"Content-Disposition: attachment; filename=note.txt",
		"",
		"attachment content should be ignored",
		"--mix456--",
		"",
	}, "\r\n")
	msg2, err := stdmail.ReadMessage(strings.NewReader(rawHTMLOnly))
	if err != nil {
		t.Fatal(err)
	}
	body2, err := readBody(msg2)
	if err != nil || body2 != "Code: 778899" {
		t.Fatalf("readBody(multipart html+attachment) = %q, %v", body2, err)
	}
}

func TestReadBodyAndHTMLKeepsDecodedSource(t *testing.T) {
	raw := strings.Join([]string{
		"Content-Type: multipart/alternative; boundary=bnd123",
		"",
		"--bnd123",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		"Verify your email",
		"--bnd123",
		"Content-Type: text/html; charset=UTF-8",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		`<style>a{color:red}</style><a href=3D"https://example.com/verify?a=3D1&amp;b=3D=`,
		`2">Verify</a>`,
		"--bnd123--",
		"",
	}, "\r\n")
	msg, err := stdmail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	body, rawHTML, err := readBodyAndHTML(msg)
	if err != nil || body != "Verify your email" {
		t.Fatalf("body = %q, %v", body, err)
	}
	want := `<style>a{color:red}</style><a href="https://example.com/verify?a=1&amp;b=2">Verify</a>`
	if rawHTML != want {
		t.Fatalf("rawHTML = %q, want %q", rawHTML, want)
	}
}

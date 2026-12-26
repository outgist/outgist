package encoding

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDecodeLineKeepsUTF8(t *testing.T) {
	in := []byte("错误: 数据库连接超时\r")
	if got := DecodeLine(in); got != "错误: 数据库连接超时" {
		t.Fatalf("got %q", got)
	}
}

func TestDecodeLineGBK(t *testing.T) {
	raw, err := GBKEncode("错误 订单处理失败: 数据库连接超时")
	if err != nil {
		t.Fatal(err)
	}
	if utf8.Valid(raw) {
		t.Fatalf("test fixture unexpectedly valid UTF-8")
	}
	want := "错误 订单处理失败: 数据库连接超时"
	if got := DecodeLine(raw); got != want {
		t.Fatalf("GBK decode = %q, want %q", got, want)
	}
}

func TestDecodeLineInvalidBytes(t *testing.T) {
	got := DecodeLine([]byte{'o', 'k', 0xff, 0xfe, '!'})
	if !utf8.ValidString(got) {
		t.Fatalf("result is not valid UTF-8: %q", got)
	}
}

func TestStripANSIAndCR(t *testing.T) {
	s := "\x1b[32m10%\x1b[0m\r\x1b[33m50%\x1b[0m\r\x1b[1;32m100%\x1b[0m"
	if got := Sanitize(s); got != "100%" {
		t.Fatalf("Sanitize = %q, want 100%%", got)
	}
	if got := StripANSI("\x1b]0;title\x07hello\x1b[0m"); got != "hello" {
		t.Fatalf("StripANSI = %q", got)
	}
}

func TestSanitizeControlChars(t *testing.T) {
	got := Sanitize("a\x00b\x07c\td   ")
	if got != "abc\td" {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeIdempotentAndTruncates(t *testing.T) {
	long := strings.Repeat("abcdefghij", 500) // 5000 chars
	once, trunc := Normalize(long)
	if !trunc {
		t.Fatal("expected truncation")
	}
	if !strings.HasSuffix(once, "...[line truncated]") {
		t.Fatalf("missing truncation marker: %q", once[len(once)-40:])
	}
	twice, _ := Normalize(once)
	if once != twice {
		t.Fatal("Normalize is not idempotent")
	}
	if n := utf8.RuneCountInString(once); n > 2100 {
		t.Fatalf("line too long after normalisation: %d runes", n)
	}
}

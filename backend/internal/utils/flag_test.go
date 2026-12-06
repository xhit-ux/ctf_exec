package utils

import (
	"regexp"
	"testing"
)

func TestFlagMountPath(t *testing.T) {
	for input, want := range map[string]string{"": "/flag", " /run/answer ": "/run/answer", "/tmp/flag": "/tmp/flag"} {
		if got, err := FlagMountPath(input); got != want || err != nil {
			t.Fatalf("路径 %q 返回 %q 和 %v，预期 %q", input, got, err, want)
		}
	}
	for _, input := range []string{"flag", "/", "/tmp", "/run/../flag", "/proc/flag", "/var/run/secrets/flag"} {
		if _, err := FlagMountPath(input); err == nil {
			t.Fatalf("应拒绝文件路径 %q", input)
		}
	}
}

func TestGenerateDynamicFlag_DefaultTemplate_UsesUUID32(t *testing.T) {
	re := regexp.MustCompile(`^flag\{[0-9a-f]{32}\}$`)
	for i := 0; i < 5; i++ {
		got := GenerateDynamicFlag("")
		if !re.MatchString(got) {
			t.Fatalf("expected default flag format flag{<uuid32>}, got=%q", got)
		}
	}
}

func TestGenerateDynamicFlag_CustomTemplate_UsesUUID32(t *testing.T) {
	re := regexp.MustCompile(`^EXECTF\{[0-9a-f]{32}\}$`)
	got := GenerateDynamicFlag("EXECTF{%s}")
	if !re.MatchString(got) {
		t.Fatalf("expected custom template with uuid32 payload, got=%q", got)
	}
}

func TestGenerateDynamicFlag_WithoutPlaceholder_AutoAppendsPayloadPlaceholder(t *testing.T) {
	re := regexp.MustCompile(`^EXECTF\{[0-9a-f]{32}\}$`)
	got := GenerateDynamicFlag("EXECTF{}")
	if !re.MatchString(got) {
		t.Fatalf("expected template to be normalized as EXECTF{%%s}, got=%q", got)
	}
}

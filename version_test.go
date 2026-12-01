package kingbase

import "testing"

func TestNewServerVersion(t *testing.T) {
	v := newServerVersion("12.1", "KingbaseES V009R001C010 on x86_64")
	if v.raw != "12.1" {
		t.Fatalf("raw = %q, want the startup server_version", v.raw)
	}
	if v.release != "KingbaseES V009R001C010 on x86_64" {
		t.Fatalf("release = %q, want the raw version() report", v.release)
	}

	fallback := newServerVersion("", "KingbaseES V009R001C010")
	if fallback.raw != "KingbaseES V009R001C010" {
		t.Fatalf("raw = %q, want the release string when no startup version is reported", fallback.raw)
	}

	if empty := newServerVersion("", ""); empty.raw != "" {
		t.Fatalf("raw = %q, want empty for an unknown version", empty.raw)
	}
}

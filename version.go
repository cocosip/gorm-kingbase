package kingbase

// serverVersion records what the server reported at connect. Only the raw
// strings are kept: a parsed form is added when the first capability gate needs
// one, because a gate may only disable a form and must rest on a live
// acceptance record rather than on version arithmetic.
type serverVersion struct {
	// raw is the startup server_version, falling back to the release string.
	raw string
	// release is the raw SELECT version() report captured by the driver.
	release string
}

func newServerVersion(rawVersion, release string) serverVersion {
	v := serverVersion{release: release}
	if rawVersion != "" {
		v.raw = rawVersion
	} else {
		v.raw = release
	}
	return v
}

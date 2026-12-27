package protocol

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// pseudoRe matches the version Go gives a build of a commit that has no tag.
var pseudoRe = regexp.MustCompile(`^v?[0-9]+\.(0\.0-|[0-9]+\.[0-9]+-([^+]*\.)?0\.)[0-9]{14}-[A-Za-z0-9]+$`)

// IsRelease reports whether version names a tagged release: not a pseudo-version,
// a build of an edited checkout (`+dirty`) or one with no version at all.
func IsRelease(version string) bool {
	return releaseRe.MatchString(version) && !pseudoRe.MatchString(version)
}

// SameVersion compares two versions, with or without their leading v.
func SameVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

// Older reports whether release a comes before b by their three numbers. A
// prerelease counts as the release it leads to. "none" is before every release.
func Older(a, b string) bool {
	numbers := func(v string) (n [3]int) {
		_, _ = fmt.Sscanf(strings.TrimPrefix(v, "v"), "%d.%d.%d", &n[0], &n[1], &n[2])
		return n
	}
	x, y := numbers(a), numbers(b)
	return slices.Compare(x[:], y[:]) < 0
}

// Pin is what v's Harness version line says, a release or none, and "" without
// such a line.
func (v Values) Pin() string { return word(v[HarnessVersion]) }

// PinWarning says how the running harness differs from the one the protocol
// file b pins, or why the two cannot be compared. It is "" when they agree and
// when b pins none.
func PinWarning(b []byte, running string) string {
	pin := Parse(b).Pin()
	switch {
	case !releaseRe.MatchString(pin) || SameVersion(pin, running):
		return ""
	case !IsRelease(running):
		return fmt.Sprintf("%s pins doneness %s, which cannot be compared with this one: it is a local build, not a release (%s)", File, pin, running)
	}
	return fmt.Sprintf("%s pins doneness %s, but this is %s; install the pinned version, or move the pin with `doneness upgrade`", File, pin, running)
}

// SetPin returns the protocol file b with version in place of what its Harness
// version line says, and every other byte as it was.
func SetPin(b []byte, version string) ([]byte, error) {
	d := parse(b)
	old := d.values.Pin()
	at := d.at[HarnessVersion]
	if len(at) != 1 || old == "" {
		return nil, fmt.Errorf("%s has no single **%s:** line with a value to change", File, HarnessVersion)
	}
	label := []byte("**" + HarnessVersion + ":**")
	i := 0
	for range at[0] - 1 {
		i += bytes.IndexByte(b[i:], '\n') + 1
	}
	i += bytes.Index(b[i:], label) + len(label)
	i += len(b[i:]) - len(bytes.TrimLeft(b[i:], " \t\r\n`"))
	out := slices.Concat(b[:i], []byte(version), bytes.TrimPrefix(b[i:], []byte(old)))

	want := maps.Clone(d.values)
	want[HarnessVersion] = strings.Replace(want[HarnessVersion], old, version, 1)
	if !bytes.HasPrefix(b[i:], []byte(old)) || Changed(out, want) != "" {
		return nil, errors.New("cannot tell where the value of **" + HarnessVersion + ":** is in " + File + "; change it by hand")
	}
	return out, nil
}

package provider

import (
	"bufio"
	"io"
	"regexp"
	"strings"
)

// IsChecksumFile says whether an asset name is a checksum list: ending checksums.txt, or SHA256SUMS.
func IsChecksumFile(name string) bool {
	n := strings.ToLower(name)
	return strings.HasSuffix(n, "checksums.txt") || strings.HasSuffix(n, "sha256sums")
}

var sumLine = regexp.MustCompile(`^([0-9a-fA-F]{64})[ \t]+\*?(.+?)\s*$`)

// ParseChecksums reads sha256sum's format, text or binary mode, giving each name's hash in lowercase hex. Other lines
// are skipped.
func ParseChecksums(r io.Reader) (map[string]string, error) {
	sums := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		m := sumLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		name := strings.TrimPrefix(m[2], "./")
		sums[name] = strings.ToLower(m[1])
	}
	return sums, sc.Err()
}

// DigestChecksums are the SHA256 digests ("sha256:<hex>") an API gives assets, by asset name.
func DigestChecksums(assets []Asset) map[string]string {
	sums := map[string]string{}
	for _, a := range assets {
		if hex, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && hex != "" {
			sums[a.Name] = strings.ToLower(hex)
		}
	}
	return sums
}

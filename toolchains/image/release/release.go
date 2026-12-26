// Package release derives image tags, formats image digests, hashes image
// definitions, and reads image indexes. It also retries requests that reach a
// rate limit. It does not import Dagger, so `go test` runs its tests without an
// engine.
package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// IsPrerelease reports whether a version has a pre-release identifier, such as
// "v1.0.0-rc.1". It ignores build metadata, which can also contain hyphens, as
// in "v1.0.0+build-1".
func IsPrerelease(version string) bool {
	version, _, _ = strings.Cut(version, "+")
	return strings.Contains(version, "-")
}

// VersionTags returns the image tags of a version, with the exact version
// first. Each shorter prefix of the version and the rolling tag follow it. For
// example, "v1.2.3" with the rolling tag "latest" yields "v1.2.3", "v1.2",
// "v1", and "latest". The tags have a "v" prefix only when the version has one.
//
// A pre-release version yields only the exact version. VersionTags skips an
// empty rolling tag.
func VersionTags(version, rolling string) []string {
	tags := []string{version}
	if IsPrerelease(version) {
		return tags
	}

	prefix, _, _ := strings.Cut(version, "+")
	for {
		i := strings.LastIndex(prefix, ".")
		if i < 0 {
			break
		}
		prefix = prefix[:i]
		tags = append(tags, prefix)
	}
	if rolling != "" {
		tags = append(tags, rolling)
	}
	return tags
}

// HashFiles returns a hex-encoded sha256 hash of files, which maps each path to
// its contents.
func HashFiles(files map[string]string) string {
	var b strings.Builder
	for _, path := range slices.Sorted(maps.Keys(files)) {
		// The lengths keep two sets of files from joining to the same bytes.
		fmt.Fprintf(&b, "%d %s %d %s", len(path), path, len(files[path]), files[path])
	}
	hash := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(hash[:])
}

// DeduplicateDigests returns the first reference to each sha256 digest. It
// drops each reference that does not have a digest.
func DeduplicateDigests(refs []string) []string {
	seen := make(map[string]bool)
	var unique []string
	for _, ref := range refs {
		_, digest, ok := strings.Cut(ref, "@sha256:")
		if !ok || seen[digest] {
			continue
		}
		seen[digest] = true
		unique = append(unique, ref)
	}
	return unique
}

// FormatDigestChecksums converts references of the form
// "registry/image:tag@sha256:hex" to the lines that the subject-checksums input
// of actions/attest-build-provenance reads. Each digest yields one
// "hex  registry/image" line. The line omits the tag, because an attestation
// describes a digest.
func FormatDigestChecksums(refs []string) string {
	var b strings.Builder
	for _, ref := range DeduplicateDigests(refs) {
		name, digest, _ := strings.Cut(ref, "@sha256:")
		fmt.Fprintf(&b, "%s  %s\n", digest, trimTag(name))
	}
	return b.String()
}

// IndexPlatforms returns the platforms that an image index lists, such as
// "linux/amd64". It lists platforms that differ only in their variant one time,
// and it skips the entries of attestations, whose platform is "unknown". The
// list is empty when the manifest is not an index.
func IndexPlatforms(manifest []byte) ([]string, error) {
	var index struct {
		Manifests []struct {
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(manifest, &index); err != nil {
		return nil, err
	}
	platforms := []string{}
	for _, m := range index.Manifests {
		platform := m.Platform.OS + "/" + m.Platform.Architecture
		if m.Platform.OS == "" || m.Platform.OS == "unknown" || slices.Contains(platforms, platform) {
			continue
		}
		platforms = append(platforms, platform)
	}
	return platforms, nil
}

// RegistryHost returns the host and the optional port of an image repository.
// For example, "ghcr.io/acme/app" yields "ghcr.io".
func RegistryHost(repository string) string {
	host, _, _ := strings.Cut(repository, "/")
	return host
}

// trimTag removes the tag from an image name. A colon before the last slash
// belongs to the port of the registry.
func trimTag(name string) string {
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		return name[:i]
	}
	return name
}

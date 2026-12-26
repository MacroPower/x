package release_test

import (
	"reflect"
	"testing"

	"dagger/image/release"
)

func TestIsPrerelease(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		version string
		want    bool
	}{
		"stable":                {version: "v1.2.3", want: false},
		"stable without v":      {version: "1.2.3", want: false},
		"release candidate":     {version: "v1.0.0-rc.1", want: true},
		"without v":             {version: "1.0.0-beta.1", want: true},
		"build metadata":        {version: "v1.0.0+21AF26D3", want: false},
		"hyphens in metadata":   {version: "v1.0.0+21AF26D3---117B344092BD", want: false},
		"pre-release and build": {version: "v1.0.0-rc.1+build.5", want: true},
	}
	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := release.IsPrerelease(tc.version); got != tc.want {
				t.Errorf("IsPrerelease(%q) = %t, want %t", tc.version, got, tc.want)
			}
		})
	}
}

func TestVersionTags(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		version string
		rolling string
		want    []string
	}{
		"v prefix":       {version: "v1.2.3", rolling: "latest", want: []string{"v1.2.3", "v1.2", "v1", "latest"}},
		"without v":      {version: "2.6.10", rolling: "rolling", want: []string{"2.6.10", "2.6", "2", "rolling"}},
		"two parts":      {version: "2.6", rolling: "rolling", want: []string{"2.6", "2", "rolling"}},
		"one part":       {version: "2", rolling: "rolling", want: []string{"2", "rolling"}},
		"no rolling tag": {version: "v1.2.3", want: []string{"v1.2.3", "v1.2", "v1"}},
		"pre-release":    {version: "v1.0.0-rc.1", rolling: "latest", want: []string{"v1.0.0-rc.1"}},
	}
	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := release.VersionTags(tc.version, tc.rolling); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("VersionTags(%q, %q) = %v, want %v", tc.version, tc.rolling, got, tc.want)
			}
		})
	}
}

func TestHashFiles(t *testing.T) {
	t.Parallel()

	base := release.HashFiles(map[string]string{"a": "1", "b": "2"})
	if got := release.HashFiles(map[string]string{"b": "2", "a": "1"}); got != base {
		t.Errorf("HashFiles() = %q for equal files, want %q", got, base)
	}

	tcs := map[string]map[string]string{
		"changed contents": {"a": "1", "b": "3"},
		"renamed file":     {"a": "1", "c": "2"},
		"removed file":     {"a": "1"},
		"moved boundary":   {"a": "1b", "": "2"},
	}
	for name, files := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := release.HashFiles(files); got == base {
				t.Errorf("HashFiles(%v) = %q, want another hash", files, got)
			}
		})
	}
}

func TestDeduplicateDigests(t *testing.T) {
	t.Parallel()

	refs := []string{
		"ghcr.io/x:latest@sha256:aaa",
		"ghcr.io/x:v1@sha256:aaa",
		"ghcr.io/x:v1.2@sha256:bbb",
		"no-digest",
	}
	want := []string{"ghcr.io/x:latest@sha256:aaa", "ghcr.io/x:v1.2@sha256:bbb"}
	if got := release.DeduplicateDigests(refs); !reflect.DeepEqual(got, want) {
		t.Errorf("DeduplicateDigests() = %v, want %v", got, want)
	}
}

func TestFormatDigestChecksums(t *testing.T) {
	t.Parallel()

	refs := []string{
		"ghcr.io/x:latest@sha256:aaa",
		"ghcr.io/x:v1@sha256:aaa",
		"localhost:5000/x:v1@sha256:bbb",
		"localhost:5000/y@sha256:ccc",
	}
	want := "aaa  ghcr.io/x\nbbb  localhost:5000/x\nccc  localhost:5000/y\n"
	if got := release.FormatDigestChecksums(refs); got != want {
		t.Errorf("FormatDigestChecksums() = %q, want %q", got, want)
	}
}

func TestIndexPlatforms(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		manifest string
		want     []string
		err      bool
	}{
		"index": {
			manifest: `{"manifests": [
				{"platform": {"os": "linux", "architecture": "amd64"}},
				{"platform": {"os": "unknown", "architecture": "unknown"}},
				{"platform": {"os": "linux", "architecture": "arm", "variant": "v6"}},
				{"platform": {"os": "linux", "architecture": "arm", "variant": "v7"}},
				{"platform": {"os": "linux", "architecture": "arm64", "variant": "v8"}}
			]}`,
			want: []string{"linux/amd64", "linux/arm", "linux/arm64"},
		},
		"single platform": {manifest: `{"config": {}, "layers": []}`, want: []string{}},
		"not JSON":        {manifest: "not found", err: true},
	}
	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := release.IndexPlatforms([]byte(tc.manifest))
			if (err != nil) != tc.err {
				t.Fatalf("IndexPlatforms() error = %v, want error %t", err, tc.err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("IndexPlatforms() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRegistryHost(t *testing.T) {
	t.Parallel()

	tcs := map[string]string{
		"ghcr.io/acme/app":   "ghcr.io",
		"localhost:5000/app": "localhost:5000",
		"ghcr.io":            "ghcr.io",
	}
	for in, want := range tcs {
		if got := release.RegistryHost(in); got != want {
			t.Errorf("RegistryHost(%q) = %q, want %q", in, got, want)
		}
	}
}

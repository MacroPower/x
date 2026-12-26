package image

import (
	"context"
	"fmt"

	"dagger.io/dagger/core"
)

const (
	// The goreleaser toolchain pins cosign too, because it installs the binary
	// into release containers. Renovate updates both pins together.
	cosignVersion = "v3.1.7" // renovate: datasource=github-releases depName=sigstore/cosign
	cosignImage   = "gcr.io/projectsigstore/cosign:" + cosignVersion

	debianImage = "public.ecr.aws/docker/library/debian:13-slim" // renovate: datasource=docker depName=public.ecr.aws/docker/library/debian
)

// signKeyless signs each digest with cosign keyless signing (Fulcio and
// Rekor). Cosign requests its own OIDC tokens through the request URL and the
// request token, so a token cannot expire before cosign uses it.
func signKeyless(
	ctx context.Context,
	digests []string,
	oidcRequestURL string,
	oidcRequestToken *core.Secret,
	registryHost string,
	registryUsername string,
	registryPassword *core.Secret,
) error {
	ctr := withRegistryConfig(core.NewContainer().From(cosignImage), registryHost, registryUsername, registryPassword).
		WithEnvVariable("ACTIONS_ID_TOKEN_REQUEST_URL", oidcRequestURL).
		WithSecretVariable("ACTIONS_ID_TOKEN_REQUEST_TOKEN", oidcRequestToken)
	for _, digest := range digests {
		if _, err := ctr.WithExec([]string{"cosign", "sign", digest, "--yes"}).Sync(ctx); err != nil {
			return fmt.Errorf("sign %s: %w", digest, err)
		}
	}
	return nil
}

// withRegistryConfig mounts the registry credentials for tools such as cosign
// and crane. They use their own registry clients, which do not read the
// registry credentials of Dagger. The container is unchanged when password is
// nil.
func withRegistryConfig(ctr *core.Container, host, username string, password *core.Secret) *core.Container {
	if password == nil {
		return ctr
	}
	return ctr.
		WithMountedFile("/tmp/docker/config.json", dockerConfig(host, username, password)).
		WithEnvVariable("DOCKER_CONFIG", "/tmp/docker")
}

// dockerConfig returns a Docker config.json file that holds the registry
// credentials. It writes the file in a container, so the password remains a
// [core.Secret] in this module.
func dockerConfig(host, username string, password *core.Secret) *core.File {
	return core.NewContainer().
		From(debianImage).
		WithEnvVariable("REG_HOST", host).
		WithEnvVariable("REG_USER", username).
		WithSecretVariable("REG_PASS", password).
		WithExec([]string{
			"sh", "-c",
			`printf '{"auths":{"%s":{"auth":"%s"}}}' "$REG_HOST" "$(printf '%s:%s' "$REG_USER" "$REG_PASS" | base64 -w0)" > /tmp/config.json`,
		}).
		File("/tmp/config.json")
}

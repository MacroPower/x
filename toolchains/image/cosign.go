package image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"dagger.io/dagger/core"
)

const (
	// The goreleaser toolchain pins cosign too, because it installs the binary
	// into release containers. Renovate updates both pins together.
	cosignVersion = "v3.1.7" // renovate: datasource=github-releases depName=sigstore/cosign
	cosignImage   = "gcr.io/projectsigstore/cosign:" + cosignVersion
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
	ctr, err := withRegistryConfig(ctx, core.NewContainer().From(cosignImage),
		registryHost, registryUsername, registryPassword)
	if err != nil {
		return err
	}
	ctr = ctr.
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
//
// The function builds the file without a helper container, so a registry that
// limits the pull rate of the helper image cannot fail a publish.
func withRegistryConfig(
	ctx context.Context,
	ctr *core.Container,
	host, username string,
	password *core.Secret,
) (*core.Container, error) {
	if password == nil {
		return ctr, nil
	}
	plaintext, err := password.Plaintext(ctx)
	if err != nil {
		return nil, fmt.Errorf("read registry password: %w", err)
	}
	config, err := json.Marshal(map[string]any{
		"auths": map[string]any{
			host: map[string]string{
				"auth": base64.StdEncoding.EncodeToString([]byte(username + ":" + plaintext)),
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("encode registry config: %w", err)
	}
	// The name holds the host and the username, so the credentials of two
	// registries do not replace each other.
	secret := core.SetSecret("registry-config:"+username+"@"+host, string(config))
	return ctr.
		WithMountedSecret("/tmp/docker/config.json", secret,
			// The user of an image is not always root, so each user can read
			// the file.
			core.ContainerWithMountedSecretOpts{Owner: "0:0", Mode: 0o444}).
		WithEnvVariable("DOCKER_CONFIG", "/tmp/docker"), nil
}

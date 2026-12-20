# Docker deployment qualification

Run this recipe on one disposable Linux server, either `linux/amd64` or `linux/arm64`.
No project code depends on the architecture: the binaries are cross-compiled from the
same sources and the image is built on the destination, so one architecture qualifies
both. Run the clients from another machine, such as the operator's computer, and use a
separate, disposable Git remote for the Git cases. Run the native and Docker performance
runs on the same server, one after the other. Record the source revision, whether the checkout is modified,
kernel, CPU, memory, Go, Node, Python, Caddy, Docker Engine, Compose and Buildx versions.
Keep the evidence and any local CA public certificate separate from private keys, backups,
credentials and Matter bearer handles.

## 1. Build the fixture and the image

The fixture has a React publication, a 2 MiB text Matter and the
`/root/qualification/qualification.compose` DSL. The DSL calls a compiled Go Wrapper
and then a Python Wrapper and returns `{"echo":"qualification via Python"}`.
The fixture Python Wrapper uses the SDK's standard-library transport. The official-style
Python base used by this recipe must provide `/usr/local/bin/python3`. Use a digest-pinned
base and a private qualification image registry.

Prepare the build environment with the recorded toolchains. The Docker campaign used
Node 22.20.0 with npm 11.6.0. The npm 10.9.3 bundled in that Node image refused the
nested optional `lightningcss` dependencies in the existing lockfile.

```sh
set -eu
platform=linux/arm64    # Or linux/amd64: the platform of the server.
work=$(mktemp -d)
BASE_IMAGE='registry.example/python@sha256:<base-digest>'
IMAGE_TAG='registry.example/qualification/brique:<unique-tag>'
npm ci
npm run build:runtime -- --output "$work/runtime"
node scripts/campaign/deployment-fixture.mjs "$work/fixture" "$platform" "$work/runtime" \
  > "$work/fixture.json"

launcher="$work/runtime/bin/brique-launcher"
inventory="$work/fixture/wrapper-manifest/wrappers.json"
wrapper_digest="sha256:$(sha256sum "$inventory" | cut -d ' ' -f 1)"
"$launcher" deployment verify-wrappers "$inventory" "$wrapper_digest" "$platform" \
  "$work/fixture/wrapper-artifacts"
docker buildx build --platform "$platform" --push --tag "$IMAGE_TAG" \
  --metadata-file "$work/image.json" \
  --build-arg BASE_IMAGE="$BASE_IMAGE" \
  --build-arg WRAPPER_MANIFEST_DIGEST="$wrapper_digest" \
  --build-context runtime-package="$work/runtime" \
  --build-context wrapper-artifacts="$work/fixture/wrapper-artifacts" \
  --build-context wrapper-manifest="$work/fixture/wrapper-manifest" deploy
```

Set `BRIQUE_IMAGE` to the registry repository followed by `@` and the
`containerimage.digest` reported in `image.json`. Pull that exact reference into the
host cache. Repeat the runtime and inventory build on the same recorded inputs and
compare their manifests. Record the build digests and inspect the resulting image
config, history and filesystem for credentials. Perform the negative checks on copies of
the fixture. Change one byte of an artifact, remove an interpreted import, change
`run.cmd` and replace a Capacity binding with one absent from the inventory. Verify that
build or the image's `check` command refuses each changed input.

## 2. Provision and start

On the deployment host, work as the instance maintenance account, UID/GID 10001, with
access to Docker and the native Launcher. Set `BRIQUE_HOST_LAUNCHER` to the matching
native Launcher. Use a fresh canonical deployment directory owned by the account.
Set `BRIQUE_BIND_IP` to the host IPv4 on the private test network. Set
`BRIQUE_PROXY_IMAGE` to the locally installed Caddy digest reference. The client machine
must reach the bind IP on port 443.

```sh
export BRIQUE_PROJECT=brique-qualification
export BRIQUE_DEPLOY_DIR=/srv/brique/brique-qualification
export BRIQUE_PUBLICATION_DIR="$BRIQUE_DEPLOY_DIR/publication"
export BRIQUE_HOST_LAUNCHER="$launcher"
export BRIQUE_BIND_IP='<test-network IPv4>'
export BRIQUE_PROXY_IMAGE='registry.example/caddy@sha256:<proxy-digest>'
export BRIQUE_IMAGE='registry.example/qualification/brique@sha256:<image-digest>'
generation=$(jq -er .publication "$work/fixture.json")
commit=$(jq -er .provenance.vcs_revision "$work/runtime/brique-runtime.json")
origin="https://$BRIQUE_BIND_IP"

umask 077
mkdir -p "$BRIQUE_DEPLOY_DIR/launcher" "$BRIQUE_DEPLOY_DIR/machine" \
  "$BRIQUE_DEPLOY_DIR/proxy/data" "$BRIQUE_DEPLOY_DIR/proxy/trust" "$BRIQUE_PUBLICATION_DIR"
cp -R "$work/fixture/instance" "$BRIQUE_DEPLOY_DIR/instance"
mv "$work/fixture/publication" "$BRIQUE_PUBLICATION_DIR/$generation"
deploy/brique-admin security init --instance "$BRIQUE_PROJECT" > "$work/identity.txt"
fingerprint=$(awk '/instance signing key/ {print $NF}' "$work/identity.txt")

jq -n --arg alias "$BRIQUE_PROJECT" --arg fingerprint "$fingerprint" \
  --arg image "${BRIQUE_IMAGE##*@}" --arg platform "$platform" --arg commit "$commit" \
  --arg wrappers "$wrapper_digest" --arg dir "$BRIQUE_DEPLOY_DIR" \
  --arg origin "$origin" --arg generation "$generation" '{
    format:"brique.deployment", version:"1", alias:$alias, expected_public_key_fingerprint:$fingerprint,
    runtime:{commit:$commit, platform:$platform, image_digest:$image, wrapper_manifest_digest:$wrappers},
    paths:{instance:($dir+"/instance"), security:($dir+"/machine"), publication:($dir+"/publication")},
    publication:{strategy:"prebuilt",generation:$generation},
    web:{profile:"private",public_origin:$origin,trusted_proxy:"caddy"}
  }' > "$BRIQUE_DEPLOY_DIR/deployment.json"
"$launcher" deployment validate "$BRIQUE_DEPLOY_DIR/deployment.json" "$inventory" --json
"$launcher" deployment caddyfile "$BRIQUE_DEPLOY_DIR/deployment.json" > "$BRIQUE_DEPLOY_DIR/proxy/Caddyfile"

deploy/brique-admin security --offline principal add public.web --kind public
deploy/brique-admin security --offline grant add public.web read /root/matter/m_qualification
for capacity in qualification.compose go.echo python.echo; do
  deploy/brique-admin security --offline grant add public.web call "/root/qualification/capacity/$capacity"
done
deploy/brique-admin security --offline apply
deploy/brique-admin start > "$work/start.json"
deploy/brique-admin security status > "$work/security-status.txt"
```

Give the client Caddy's public local CA certificate from
`proxy/data/caddy/pki/authorities/local/root.crt`. Transfer it separately over SSH.
Record the one-time output of `deploy/brique-admin status`, the runtime and Wrapper
manifests, the publication ID and the durable Matter digest. Readiness is the
Launcher state `ready` and a successful HTTPS request to the published UI.

## 3. Run profile Q

Profile Q uses two simultaneous anonymous WebSocket clients, 32 compositions per
client, one reconnect per client and two verified 2 MiB Matter downloads per client.
Calls are paced at eight per second per client, within the public admission limits.
Warm latency is measured end to end. The first call is reported separately and
includes the on-demand Go Wrapper build in native development mode. Throughput includes
reconnects and transfers. Run three samples with the same client count, workload and host allocation.
Use three fresh starts for comparable first-call measurements.

On a native test host with Caddy and an IPv4 address on a test network, run the same
client and fixture with the native engine, web host and proxy.

```sh
node scripts/campaign/matter-proxy-m4.mjs --runtime "$work/runtime" --profile-q > "$work/q-native.json"
```

On the client machine run the client against the private Docker deployment. Use the CA
delivered over SSH and the exact declared origin.

```sh
NODE_EXTRA_CA_CERTS=/secure/qualification-root.crt \
  node scripts/campaign/deployment-load.mjs "$origin" 2 32 > q-docker.json
```

For the resource run, use 2 clients with 500 calls per client. Pass
`--q-calls 500` to the native campaign and `2 500` to the Docker load client. Sample
`docker stats --no-stream` for the Brique and proxy containers during the run, and
record RSS and CPU for the native process tree at the same interval. Record disk usage
before and after for `instance/`, `machine/`, `launcher/`, `publication/`, Git objects
and backups. During a separate run, stop the instance with
`time deploy/brique-admin stop` while a client has an active connection and record
the client outcome, time to stop and time to readiness after restart. Check the
Matter digest and the composition again after restarting. Repeat the same sequence
outside Docker. Publish the machine resources, sample data and relative differences
alongside the verdict.

## 4. Complete the acceptance matrix

Use the [engine operating commands](../engine/README.md#docker-deployment-contract)
and retain a verdict and evidence path for every row. Extend a
copy of the prepared fixture with the named prerequisites when a row needs an optional
route, a second identity or a different signed runtime.

| Area | Operator procedure and expected evidence |
|---|---|
| Construction | Compare repeat seals and package manifests, prove both Wrapper calls on the installed image and verify the four negative checks from step 1. Run the calls with the dependency registries disabled. |
| Lifecycle | Test ordinary restart, process SIGTERM, engine and supervisor crashes, live process with failed readiness, replacement of the container and reboot of a stopped host. Verify one Launcher owner, the same image and mounts, identity and replay continuity, no orphan and a closed proxy until ready. Attempt a second project on the same durable volumes. |
| Network and UI | Test loopback-only, LAN TLS and a test DNS name with a public CA separately. From the client machine check UI catalog navigation and a public Intention, reject bad Host and Origin, verify CSP, incorrect or absent Matter bearer and resumable ranges. Repeat with parallel clients and verify channel isolation. A profile with the prepared `mcp_remote` Wrapper and a second Brique identity is needed for MCP, signed ingress and identified-browser checks. Test route switches in both states. |
| Security | Substitute an incorrect fingerprint and weaken file ownership or permissions in a copy. Verify refusal and restore via SSH with `security --offline doctor` and `apply`. Verify online activation and the effective generation. Rotate and revoke a throwaway Wrapper secret, then restart its process. Inspect sanitized evidence and the isolation of machine and Git mounts. |
| Git | Provision the exact HTTPS and SSH remotes on separate test deployments. Verify clean fast-forward, dirty refusal, divergence and local commit retained after rejected push. Pull a new DSL with existing bindings, verify it after restart, then try changing the Wrapper launch, adding a dependency, and invoking an absent Wrapper. Confirm a policy source change remains pending and an invalid prebuilt publication cannot be selected. |
| Backup and runtime | Back up cold, fence the source and restore to a fresh host with the current source checkpoint. Check state and identity, then offer a backup older than a signed exchange, an altered backup and a wrong identity. Test compatible and incompatible runtime switches. Interrupt a switch after stop and after selection, then exercise recovery. Perform low-space tests on a disposable filesystem. |
| Performance | Collect the native and Docker Q outputs, resource samples, disk footprint and stop timing. Recheck under Matter back-pressure and stalled clients. Record the maximum qualified workload and the tested CPU, memory and storage envelope. |

Record each unavailable prerequisite as pending. Write the results and limits of a campaign in a qualification report next to
this file; none is published yet.

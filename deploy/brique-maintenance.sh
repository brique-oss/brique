#!/bin/sh

host_launcher() {
    "${BRIQUE_HOST_LAUNCHER:-brique-launcher}" deployment "$@"
}

record() {
    host_launcher record "$BRIQUE_DEPLOY_DIR" "$1" "$2"
}

# apply_retention removes what the deployment no longer needs (deployment.json "retention"): older backups,
# publications and images. The operation before it has succeeded, so a refusal is only reported.
apply_retention() {
    host_launcher retention "$BRIQUE_DEPLOY_DIR" "${BRIQUE_BACKUP_DIR:-$BRIQUE_DEPLOY_DIR/backups}" >&2 ||
        printf '%s
' 'Retention was not applied; the operation itself succeeded.' >&2
}

load_installed_image() {
    image_file="${BRIQUE_DEPLOY_DIR:-}/launcher/image-reference"
    if [ -n "${BRIQUE_DEPLOY_DIR:-}" ] && [ -f "$image_file" ]; then
        if [ -L "$image_file" ]; then
            printf '%s\n' 'Refusing a symbolic link for the installed image reference.' >&2
            return 1
        fi
        IFS= read -r BRIQUE_IMAGE < "$image_file"
        check_image_reference "$BRIQUE_IMAGE" 'Installed image reference'
        export BRIQUE_IMAGE
    fi
}

require_no_transition() {
    if [ -e "$BRIQUE_DEPLOY_DIR/launcher/runtime-transition.json" ] ||
        [ -L "$BRIQUE_DEPLOY_DIR/launcher/runtime-transition.json" ]; then
        printf '%s\n' 'Runtime transition pending. Use brique-admin runtime status or runtime recover.' >&2
        return 1
    fi
    if [ -e "$BRIQUE_DEPLOY_DIR/launcher/git-transition.json" ] ||
        [ -L "$BRIQUE_DEPLOY_DIR/launcher/git-transition.json" ]; then
        printf '%s\n' 'Git pull pending. Use brique-admin git recover.' >&2
        return 1
    fi
}

copy_runtime_manifest() (
    check_image_reference "$1" 'Runtime image reference'
    copy_container=$(docker create --pull never --network none "$1" check)
    trap 'docker rm "$copy_container" >/dev/null 2>&1 || true' EXIT
    docker cp "$copy_container:/opt/brique/runtime/brique-runtime.json" "$2"
)

snapshot_selection() {
    prior_selection=$(host_launcher runtime selection "$BRIQUE_DEPLOY_DIR")
    was_running=${prior_selection%% *}
    publication_id=${prior_selection#* }
    case "$was_running" in running|stopped) ;; *) return 1 ;; esac
}

cold_stop() {
    stop_proxy
    launcher_container=$(compose ps --status running -q brique)
    if [ -n "$launcher_container" ]; then
        control stop >/dev/null
    else
        host_launcher runtime mark-stopped "$BRIQUE_DEPLOY_DIR"
        was_running=stopped
    fi
}

stop_proxy() {
    if [ -n "${BRIQUE_BIND_IP:-}" ]; then
        compose stop proxy
    fi
}

detach_proxy() {
    if [ -n "${BRIQUE_BIND_IP:-}" ]; then
        compose stop proxy
        compose rm -f proxy
    fi
}

backup_create() (
    require_no_transition
    snapshot_selection
    scratch=$(mktemp -d)
    trap 'rm -rf -- "$scratch"' EXIT
    runtime_manifest="$scratch/brique-runtime.json"
    copy_runtime_manifest "${BRIQUE_IMAGE:-}" "$runtime_manifest"
    host_launcher runtime check-image "$BRIQUE_DEPLOY_DIR" "$BRIQUE_IMAGE" "$runtime_manifest"
    record backup begin
    cold_stop
    record backup stopped
    if ! backup=$(host_launcher backup create "$BRIQUE_DEPLOY_DIR" "${BRIQUE_BACKUP_DIR:-$BRIQUE_DEPLOY_DIR/backups}" \
        "$runtime_manifest" "$publication_id"); then
        record backup failed
        # The instance was stopped for the copy: give it back its previous operating state.
        if [ "$was_running" = running ]; then
            lifecycle start >&2 || true
        fi
        return 1
    fi
    record backup checkpointed
    printf '%s\n' "$backup"
    if [ "$was_running" = running ]; then
        lifecycle start >&2
        record backup ready
    fi
    record backup complete
    apply_retention
)

# backup_restore restores into BRIQUE_DEPLOY_DIR, a new directory, and installs there this deployment's ./admin,
# deploy/ and host/brique-launcher: the restored deployment is then administered from its own directory.
backup_restore() (
    scratch=$(mktemp -d)
    trap 'rm -rf -- "$scratch"' EXIT
    runtime_manifest="$scratch/brique-runtime.json"
    copy_runtime_manifest "${BRIQUE_IMAGE:-}" "$runtime_manifest"
    host_launcher backup restore "$1" "$BRIQUE_DEPLOY_DIR" "$runtime_manifest" "$BRIQUE_IMAGE" "$2" \
        "$(dirname -- "$deployment_files")" "$3"
    record restore complete
)

# prepare_network gives the brique container about to be recreated the network it joins (compose.tls.yaml): the
# network service when the recipes in place declare it, nothing otherwise. Recipes that do not declare it (a return
# to tooling from before it) publish port 443 on brique itself, so a network container left by newer recipes is
# removed first. The brique container is stopped at this point.
prepare_network() {
    [ -n "${BRIQUE_BIND_IP:-}" ] || return 0
    if compose config --services | grep -qx network; then
        compose up -d --no-build --pull never --no-recreate network
    else
        holder=$(docker ps -aq --filter "label=com.docker.compose.project=$BRIQUE_PROJECT" \
            --filter "label=com.docker.compose.service=network")
        if [ -n "$holder" ]; then
            docker rm -f $holder >/dev/null
        fi
    fi
}

boot_transition() {
    load_installed_image &&
        prepare_network &&
        compose up -d --force-recreate --no-deps --no-build --pull never brique &&
        wait_for_launcher &&
        control start >/dev/null || return 1
    if [ "$1" = stopped ]; then
        control stop >/dev/null || return 1
    fi
}

finish_transition() {
    record "$1" ready &&
        host_launcher runtime complete "$BRIQUE_DEPLOY_DIR" &&
        record "$1" complete || return 1
    if [ "$2" = running ] && [ -n "${BRIQUE_BIND_IP:-}" ]; then
        compose up -d --force-recreate --no-deps --no-build --pull never proxy
    fi
}

# restore_previous_tooling puts back the tooling an Update replaced (review F-09), which the Launcher kept in
# .tooling-previous before it wrote the new one: the scripts and recipes of deploy/ and the proxy configuration, and
# with "all" the maintenance launcher too, after which the copy is forgotten. Each file is replaced by a rename, so a
# script that runs keeps reading the version it started with. Without a copy there is nothing to do.
restore_previous_tooling() {
    previous_tooling="$BRIQUE_DEPLOY_DIR/.tooling-previous"
    [ -d "$previous_tooling" ] || return 0
    for kept in "$previous_tooling"/deploy/* "$previous_tooling"/proxy/Caddyfile "$previous_tooling"/host/brique-launcher; do
        [ -f "$kept" ] || continue
        destination="$BRIQUE_DEPLOY_DIR/${kept#"$previous_tooling"/}"
        if [ "$destination" = "$BRIQUE_DEPLOY_DIR/host/brique-launcher" ] && [ "${1:-}" != all ]; then
            continue
        fi
        cp -p -- "$kept" "$destination.restore" && mv -f -- "$destination.restore" "$destination" || return 1
    done
    if [ "${1:-}" = all ]; then
        rm -rf -- "$previous_tooling"
    fi
}

runtime_recover() {
    record runtime-recover begin
    detach_proxy
    compose stop brique
    recover_state=$(host_launcher runtime recover "$BRIQUE_DEPLOY_DIR")
    record runtime-recover selected
    # The previous image comes back with the recipes and proxy configuration it was installed with; the maintenance
    # launcher that staged the transition finishes it, then the previous one is put back too.
    restore_previous_tooling
    if ! boot_transition "$recover_state"; then
        compose stop brique || true
        record runtime-recover failed
        return 1
    fi
    finish_transition runtime-recover "$recover_state" || return 1
    restore_previous_tooling all
}

runtime_switch() (
    require_no_transition
    candidate_image=$1
    candidate_manifest=$2
    previous_image=${BRIQUE_IMAGE:-}
    snapshot_selection
    scratch=$(mktemp -d)
    trap 'rm -rf -- "$scratch"' EXIT
    previous_runtime="$scratch/previous.json"
    candidate_runtime="$scratch/candidate.json"
    copy_runtime_manifest "$previous_image" "$previous_runtime"
    copy_runtime_manifest "$candidate_image" "$candidate_runtime"
    host_launcher runtime check "$BRIQUE_DEPLOY_DIR" "$candidate_manifest" "$previous_image" "$candidate_image" \
        "$previous_runtime" "$candidate_runtime"
    record runtime-switch begin
    cold_stop
    record runtime-switch stopped
    if ! backup=$(host_launcher backup create "$BRIQUE_DEPLOY_DIR" "${BRIQUE_BACKUP_DIR:-$BRIQUE_DEPLOY_DIR/backups}" \
        "$previous_runtime" "$publication_id"); then
        record runtime-switch failed
        # Nothing was switched: give the instance back its previous operating state.
        if [ "$was_running" = running ]; then
            lifecycle start >&2 || true
        fi
        return 1
    fi
    record runtime-switch checkpointed
    detach_proxy
    compose stop brique
    host_launcher runtime stage "$BRIQUE_DEPLOY_DIR" "$candidate_manifest" "$previous_image" "$candidate_image" \
        "$previous_runtime" "$candidate_runtime" "$backup" "$was_running"
    record runtime-switch selected
    if ! boot_transition "$was_running"; then
        record runtime-switch failed
        runtime_recover
        printf '%s\n' 'Candidate runtime failed verification. The previous image is selected.' >&2
        return 1
    fi
    finish_transition runtime-switch "$was_running" || return 1
    # The new tooling is the one of the running image: the copy of the previous one is no longer needed.
    rm -rf -- "$BRIQUE_DEPLOY_DIR/.tooling-previous"
    apply_retention
)

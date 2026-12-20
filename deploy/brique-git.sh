#!/bin/sh

git_role() {
    docker compose -f "$deployment_files/compose.git.yaml" run --rm --no-deps --pull never -T brique-git "$@"
}

git_check_candidate() {
    docker compose -f "$deployment_files/compose.git.yaml" run --rm --no-deps --pull never -T brique-git-check
}

git_preflight() {
    require_no_transition
    check_image_reference "${BRIQUE_IMAGE:-}" BRIQUE_IMAGE
    check_image_reference "${BRIQUE_GIT_IMAGE:-}" BRIQUE_GIT_IMAGE
    check_directory "$BRIQUE_DEPLOY_DIR/instance/root"
    check_directory "$BRIQUE_DEPLOY_DIR/git-stage"
    check_directory "$BRIQUE_DEPLOY_DIR/git-credential"
    check_manifest
    host_launcher git check-host "$BRIQUE_DEPLOY_DIR"
}

git_ensure_launcher() {
    if ! control status >/dev/null 2>&1; then
        compose up -d --no-build --pull never --no-recreate brique && wait_for_launcher
    fi
}

git_finish_pull() {
    git_phase=$1
    git_wanted=$2
    git_publication=$3
    if [ -n "$git_publication" ]; then
        selected=$(host_launcher runtime selection "$BRIQUE_DEPLOY_DIR") || return 1
        if [ "${selected#* }" != "$git_publication" ]; then
            git_ensure_launcher && control publish "$git_publication" >/dev/null || return 1
        fi
    fi
    if [ "$git_wanted" = running ]; then
        git_ensure_launcher && control start >/dev/null || return 1
    fi
    host_launcher git complete "$BRIQUE_DEPLOY_DIR" "$git_phase" || return 1
    if [ "$git_wanted" = running ] && [ -n "${BRIQUE_BIND_IP:-}" ]; then
        compose up -d --no-build --pull never --no-recreate proxy
    fi
}

git_recover() {
    previous=$(host_launcher git recovery-selection "$BRIQUE_DEPLOY_DIR")
    recover_wanted=${previous%% *}
    recover_publication=${previous#* }
    record git-recover begin
    cold_stop
    git_role recover-pull
    git_finish_pull recovered "$recover_wanted" "$recover_publication"
    record git-recover complete
}

git_resume_after_failure() {
    if [ "$was_running" = running ]; then
        lifecycle start >&2 || return 1
    fi
}

git_pull() (
    next_publication=$1
    git_preflight
    snapshot_selection
    prepared=$(git_role prepare-pull)
    case "$prepared" in
        current)
            printf '%s\n' 'Checkout already matches the declared branch.' >&2
            # The last line of stdout is the result the Launcher reads (the words above are for people).
            printf '%s\n' '{"kind":"pull","result":"current"}'
            return 0
            ;;
        candidate) ;;
        *) return 1 ;;
    esac
    git_check_candidate
    host_launcher git check-publication "$BRIQUE_DEPLOY_DIR" "$publication_id" "$next_publication"
    scratch=$(mktemp -d)
    trap 'rm -rf -- "$scratch"' EXIT
    runtime_manifest="$scratch/brique-runtime.json"
    copy_runtime_manifest "$BRIQUE_IMAGE" "$runtime_manifest"
    host_launcher runtime check-image "$BRIQUE_DEPLOY_DIR" "$BRIQUE_IMAGE" "$runtime_manifest"
    record git-pull begin
    cold_stop
    record git-pull stopped
    if ! backup=$(host_launcher backup create "$BRIQUE_DEPLOY_DIR" "${BRIQUE_BACKUP_DIR:-$BRIQUE_DEPLOY_DIR/backups}" \
        "$runtime_manifest" "$publication_id"); then
        record git-pull failed
        git_resume_after_failure
        return 1
    fi
    record git-pull checkpointed
    if ! host_launcher git begin "$BRIQUE_DEPLOY_DIR" "$backup" "$publication_id" "$next_publication" "$was_running"; then
        record git-pull failed
        if [ ! -e "$BRIQUE_DEPLOY_DIR/launcher/git-transition.json" ]; then
            git_resume_after_failure
        fi
        return 1
    fi
    if ! git_role apply-pull || ! git_finish_pull applied "$was_running" "$next_publication"; then
        record git-pull failed
        if [ -f "$BRIQUE_DEPLOY_DIR/launcher/git-transition.json" ]; then
            git_recover
        fi
        return 1
    fi
    record git-pull complete
    apply_retention
    git_role report
)

git_push() (
    message=$1
    case "$message" in
        *[![:space:]]*) ;;
        *) printf '%s\n' 'A Git push requires a commit message.' >&2; return 1 ;;
    esac
    git_preflight
    git_role status >/dev/null
    snapshot_selection
    record git-push begin
    cold_stop
    record git-push stopped
    push_result=0
    if git_role prepare-push && git_check_candidate; then
        git_role push "$message" || push_result=$?
    else
        push_result=1
    fi
    if [ "$was_running" = running ]; then
        lifecycle start >&2
        record git-push ready
    fi
    if [ "$push_result" -eq 0 ]; then
        record git-push complete
    else
        record git-push failed
    fi
    return "$push_result"
)

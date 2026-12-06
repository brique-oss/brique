# syntax=docker/dockerfile:1

# Supply a digest-pinned Linux base containing the Wrappers' system libraries.
ARG BASE_IMAGE
FROM ${BASE_IMAGE} AS prepared
ARG BASE_IMAGE
ARG TARGETPLATFORM
ARG WRAPPER_MANIFEST_DIGEST
USER 0:0

COPY --from=runtime-package --chown=10001:10001 / /opt/brique/runtime/
COPY --from=wrapper-artifacts --chown=10001:10001 / /opt/brique/wrappers/
COPY --from=wrapper-manifest --chown=10001:10001 /wrappers.json /opt/brique/wrappers.json

RUN case "$BASE_IMAGE" in *@sha256:*) ;; *) exit 1 ;; esac \
    && printf '%s\n' "$WRAPPER_MANIFEST_DIGEST" > /opt/brique/wrappers.digest

USER 10001:10001
RUN /opt/brique/runtime/bin/brique-launcher deployment verify-wrappers \
         /opt/brique/wrappers.json "$WRAPPER_MANIFEST_DIGEST" "$TARGETPLATFORM" /opt/brique/wrappers \
    && /opt/brique/runtime/bin/brique-launcher runtime inspect /opt/brique/runtime | grep -q 'compatible=true$'

FROM prepared AS runtime
COPY --chmod=0555 prepared-entrypoint.sh /opt/brique/prepared-entrypoint
ENTRYPOINT ["/opt/brique/prepared-entrypoint"]
CMD ["run"]

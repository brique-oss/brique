# syntax=docker/dockerfile:1
# The image that compiles and prepares the Wrappers of this instance for deployment.
# Keep it in step with them: a Wrapper in another language or a new system library belongs here.
# The images come from images.json, pinned by digest; base and builder share one distribution
# so the Python environments prepared here run unchanged in the runtime image.
ARG BUILDER_IMAGE
ARG GO_IMAGE
ARG RUST_IMAGE
FROM ${GO_IMAGE} AS go
FROM ${RUST_IMAGE} AS rust

FROM ${BUILDER_IMAGE}
COPY --from=go /usr/local/go /usr/local/go
COPY --from=rust /usr/local/cargo /usr/local/cargo
COPY --from=rust /usr/local/rustup /usr/local/rustup
ENV PATH=/usr/local/cargo/bin:/usr/local/go/bin:$PATH \
    CARGO_HOME=/usr/local/cargo \
    RUSTUP_HOME=/usr/local/rustup
# SWI-Prolog: the prolog environment's janus-swi builds against it.
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends swi-prolog-nox \
    && rm -rf /var/lib/apt/lists/* \
    && go version && cargo --version && python3 --version && swipl --version

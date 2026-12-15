# feedstock embedding inference service image.
#
# Build from the repository root:
#   docker build -f src/embedding/Dockerfile -t feedstock-embedding:dev .
#
# The default model is downloaded into /models at build time through
# HF_ENDPOINT (override with --build-arg HF_ENDPOINT=...); the runtime image
# loads it from the cache with HF_HUB_OFFLINE=1 and needs no network.
# Use --build-arg EMBEDDING_MODEL=... to bake a different fastembed model.

FROM python:3.12-slim

ARG HF_ENDPOINT=https://hf-mirror.com
ARG EMBEDDING_MODEL=BAAI/bge-small-zh-v1.5
ARG UV_VERSION=0.11.15
# Accept the same package-index knobs as the Compose build (defaults use PyPI;
# uv.lock pins artifact URLs, so a mirror must be reachable through the lock
# or the lock regenerated against it).
ARG PIP_INDEX_URL=https://pypi.org/simple
ARG UV_INDEX_URL=https://pypi.org/simple

ENV PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    HF_HOME=/models \
    EMBEDDING_CACHE_DIR=/models/fastembed \
    EMBEDDING_MODEL=${EMBEDDING_MODEL} \
    EMBEDDING_HOST=0.0.0.0 \
    EMBEDDING_PORT=8080 \
    PATH="/app/.venv/bin:${PATH}"

WORKDIR /app

# uv comes from PyPI (Docker Hub is not reachable in the build environment).
RUN pip install --no-cache-dir --index-url "${PIP_INDEX_URL}" "uv==${UV_VERSION}"

COPY src/embedding/pyproject.toml src/embedding/uv.lock src/embedding/README.md ./
COPY src/embedding/feedstock_embedding ./feedstock_embedding

# Install pinned runtime dependencies and the package itself (editable, so the
# copied source tree stays the single source of truth).
RUN UV_INDEX_URL="${UV_INDEX_URL}" uv sync --frozen --no-dev --no-cache

# Pre-download the model into /models/fastembed so the container starts offline.
# The mirror can return transient 5xx errors: retry a few times with generous
# hub timeouts before failing the build.
RUN for attempt in 1 2 3; do \
        HF_ENDPOINT="${HF_ENDPOINT}" EMBEDDING_MODEL="${EMBEDDING_MODEL}" \
        HF_HUB_DOWNLOAD_TIMEOUT=60 HF_HUB_ETAG_TIMEOUT=60 \
        /app/.venv/bin/python -m feedstock_embedding.predownload && exit 0; \
        echo "model predownload attempt ${attempt} failed"; \
        if [ "${attempt}" = "3" ]; then exit 1; fi; \
        sleep 5; \
    done

# Run as an unprivileged user that can read the code and the model cache.
RUN groupadd --gid 10001 feedstock \
    && useradd --uid 10001 --gid 10001 --no-create-home --home-dir /app --shell /usr/sbin/nologin feedstock \
    && chown -R feedstock:feedstock /app /models

USER 10001:10001

# The model is baked into the image; never reach out to the network at runtime.
ENV HF_HUB_OFFLINE=1

EXPOSE 8080

HEALTHCHECK --interval=10s --timeout=3s --start-period=60s --retries=3 \
    CMD python -c "import os, sys, urllib.request; port = os.environ.get('EMBEDDING_PORT', '8080'); sys.exit(0 if urllib.request.urlopen(f'http://127.0.0.1:{port}/healthz', timeout=2).status == 200 else 1)"

CMD ["python", "-m", "feedstock_embedding"]

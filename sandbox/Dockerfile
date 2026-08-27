# The sandbox image.
#
# Two things live here: the fork server that runs agent code, and the small HTTP
# service in front of it. Nothing else — no shell utilities worth calling, no
# package manager, no credentials.
#
# Built on slim rather than alpine because pydantic-core and langgraph ship
# manylinux wheels; alpine's musl would mean compiling them, and a compiler in
# the image is exactly what should not be there.

FROM python:3.11-slim-bookworm AS build

# Wheels are resolved and installed here, then copied into a runtime image that
# has never had a compiler in it.
ENV PIP_NO_CACHE_DIR=1 PIP_DISABLE_PIP_VERSION_CHECK=1
WORKDIR /build

COPY sandbox/requirements.txt ./
RUN python -m venv /opt/venv \
 && /opt/venv/bin/pip install --no-cache-dir -r requirements.txt


FROM python:3.11-slim-bookworm

# A real user with no login shell and no home worth having. The container also
# runs with --user, so this is the second of two answers to "who am I".
RUN groupadd --system --gid 10001 arena \
 && useradd --system --uid 10001 --gid arena --home-dir /nonexistent \
            --shell /usr/sbin/nologin arena

COPY --from=build /opt/venv /opt/venv
ENV PATH="/opt/venv/bin:$PATH" \
    PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONPATH="/app/sandbox:/app/agents"

WORKDIR /app
# Only the two packages the sandbox needs. Not the platform, not the engine,
# not the frontend — an image cannot leak what it does not contain.
COPY --chown=root:root sandbox/arena_sandbox /app/sandbox/arena_sandbox
COPY --chown=root:root agents/arena_agents /app/agents/arena_agents

# Owned by root, run as arena: the code is readable and not writable by the
# user executing it, so an agent cannot rewrite the sandbox it runs in.
RUN chmod -R a-w /app

USER arena:arena
EXPOSE 8200

# The service binds every interface because the container's port is published
# only to the platform's private network. See infra/README for the firewall.
ENV ARENA_SANDBOX_HOST=0.0.0.0 ARENA_SANDBOX_PORT=8200

HEALTHCHECK --interval=20s --timeout=4s --start-period=40s --retries=3 \
  CMD ["python", "-c", "import urllib.request,sys; sys.exit(0 if urllib.request.urlopen('http://127.0.0.1:8200/health', timeout=3).status==200 else 1)"]

ENTRYPOINT ["python", "-m", "arena_sandbox.service"]

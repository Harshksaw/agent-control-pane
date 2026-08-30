FROM python:3.12-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PYTHONPATH=/srv/hub \
    PIP_NO_CACHE_DIR=1

RUN apt-get update \
    && apt-get install -y --no-install-recommends curl \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /srv/hub

COPY requirements.txt requirements-dev.txt ./
RUN pip install --upgrade pip==25.2 && pip install -r requirements-dev.txt

COPY pyproject.toml alembic.ini ./
COPY migrations ./migrations
COPY app ./app
COPY tests ./tests

RUN useradd --create-home --uid 10001 hub && chown -R hub:hub /srv/hub
USER hub

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8080/api/v1/health || exit 1

CMD ["uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "8080", "--proxy-headers"]

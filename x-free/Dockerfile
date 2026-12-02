FROM python:3.12-slim

WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

COPY main.py list_members.py sokel_gen.py ./
COPY docs ./docs

ARG VERSION=
ENV PYTHONUNBUFFERED=1 SOKEL_VERSION=${VERSION}
CMD ["python", "main.py"]

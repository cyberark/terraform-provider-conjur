#!/bin/bash

docker build -f Dockerfile.tools -t tools .

docker run --rm -it -v "$PWD":/app -w /app tools bash -c "
  echo 'Running go generate...'
  go generate ./internal/...

  echo 'Running mockery...'
  mockery"

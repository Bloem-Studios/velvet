#!/bin/bash

# Build with date-based versioning and Docker tags
# Usage: ./scripts/docker-build.sh [registry]

REGISTRY=${1:-"velvet"}
VERSION=$(node scripts/generate-version.js)
DOCKER_TAG=$(node scripts/generate-version.js --docker-tag)

echo "🏗️  Building Docker image with versioning..."
echo "📅 Version: $VERSION"
echo "🏷️  Docker Tag: $DOCKER_TAG"

# Build the image
docker-compose build

# Tag the image with version tags
echo "🏷️  Tagging images..."
docker tag velvet-velvet:latest ${REGISTRY}:${VERSION}
docker tag velvet-velvet:latest ${REGISTRY}:${DOCKER_TAG}
docker tag velvet-velvet:latest ${REGISTRY}:latest

echo "✅ Build complete!"
echo "📦 Available tags:"
echo "   ${REGISTRY}:${VERSION}"
echo "   ${REGISTRY}:${DOCKER_TAG}"
echo "   ${REGISTRY}:latest"

echo ""
echo "🚀 To push to registry:"
echo "   docker push ${REGISTRY}:${VERSION}"
echo "   docker push ${REGISTRY}:${DOCKER_TAG}"
echo "   docker push ${REGISTRY}:latest"
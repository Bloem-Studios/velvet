#!/bin/bash

# Validate the monorepo GitHub Actions configuration.
echo "🔍 Validating GitHub Actions configuration..."

REPO_ROOT=$(git rev-parse --show-toplevel)

# Check if Node.js is available for version generation
if ! command -v node &> /dev/null; then
    echo "❌ Node.js is required for version generation"
    exit 1
fi

# Test version generation
echo "📅 Testing version generation..."
VERSION=$(node scripts/generate-version.js)
DOCKER_TAG=$(node scripts/generate-version.js --docker-tag)
echo "   Version: $VERSION"
echo "   Docker Tag: $DOCKER_TAG"

# Check if VERSION file exists (should not exist)
if [ -f "VERSION" ]; then
    echo "⚠️  WARNING: VERSION file exists but should be removed for date-based versioning"
fi

# Check root CI files
echo "📝 Checking GitHub Actions workflows..."
if [ ! -f "$REPO_ROOT/.github/workflows/ci.yml" ]; then
    echo "❌ Root CI workflow not found"
    exit 1
fi

if [ ! -f "$REPO_ROOT/.github/workflows/release-container.yml" ]; then
    echo "❌ Release container workflow not found"
    exit 1
fi

# Check required scripts
echo "🔧 Checking required scripts..."
if [ ! -f "scripts/generate-version.js" ]; then
    echo "❌ Version generation script not found"
    exit 1
fi

if [ ! -x "scripts/generate-version.js" ]; then
    echo "❌ Version generation script is not executable"
    exit 1
fi

# Check Docker build script
if [ ! -f "scripts/docker-build.sh" ]; then
    echo "❌ Docker build script not found"
    exit 1
fi

if [ ! -x "scripts/docker-build.sh" ]; then
    echo "❌ Docker build script is not executable"
    exit 1
fi

echo "✅ GitHub Actions configuration validation complete!"
echo ""
echo "📋 Configuration Summary:"
echo "   🏗️  Server and Web checks: root monorepo workflow"
echo "   📅 Date-based versioning: $VERSION"
echo "   🏷️  Docker tags: latest, $DOCKER_TAG, $VERSION"
echo "   🔧 Release trigger: version tags and rc tags"
echo ""
echo "🚀 Ready for local proof and GitHub Actions when publishing is authorized."

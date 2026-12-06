#!/usr/bin/env bash
set -euo pipefail

# Create and push the next patch release. Run this script from the repository
# root or let it resolve the root from the script location.
ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if ! git diff --check; then
  echo "工作区存在空白或冲突标记，请先处理后再发版。" >&2
  exit 1
fi
if git diff --name-only --diff-filter=U | grep -q .; then
  echo "工作区存在未解决的合并冲突。" >&2
  exit 1
fi
CURRENT_BRANCH="$(git branch --show-current)"
if [[ -z "$CURRENT_BRANCH" ]]; then
  echo "当前不在分支上，无法发版。" >&2
  exit 1
fi
SUSPICIOUS_FILES="$(git ls-files --others --exclude-standard | grep -E '(^|/)(\.env($|\.)|.*\.(pem|key|p12|db|sqlite|log|gguf|safetensors|ckpt|pt|bin)$|objects/|models/|\.modeldock-)' || true)"
if [[ -n "$SUSPICIOUS_FILES" ]]; then
  echo "发现疑似敏感信息、模型文件或本地数据，已停止发版：" >&2
  printf '%s\n' "$SUSPICIOUS_FILES" >&2
  exit 1
fi

VERSION_FILE="internal/version/version.go"
CURRENT="$(sed -nE 's/.*Value = "([0-9]+\.[0-9]+\.[0-9]+)".*/\1/p' "$VERSION_FILE" | head -n 1)"
if [[ ! "$CURRENT" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "无法读取当前版本号。" >&2
  exit 1
fi
IFS=. read -r MAJOR MINOR PATCH <<< "$CURRENT"
NEXT="$MAJOR.$MINOR.$((PATCH + 1))"
TAG="v$NEXT"

if git rev-parse "$TAG" >/dev/null 2>&1; then
  echo "版本 $TAG 已存在。" >&2
  exit 1
fi

python3 - "$VERSION_FILE" "$NEXT" <<'PY'
from pathlib import Path
import re
import sys

path = Path(sys.argv[1])
next_version = sys.argv[2]
text = path.read_text()
updated, count = re.subn(r'(Value\s*=\s*")[0-9]+\.[0-9]+\.[0-9]+("\s*)', rf'\g<1>{next_version}\g<2>', text, count=1)
if count != 1:
    raise SystemExit("无法更新版本号")
path.write_text(updated)
PY

DATE="$(date +%Y-%m-%d)"
NOTES="${RELEASE_NOTES:-本次版本包含当前工作区中的功能、修复和界面优化。}"
CHANGELOG_TMP="$(mktemp)"
{
  printf '# Changelog\n\n## %s - %s\n\n### Changes\n\n- %s\n\n' "$TAG" "$DATE" "$NOTES"
  sed '1{/^# Changelog$/d;}' CHANGELOG.md
} > "$CHANGELOG_TMP"
mv "$CHANGELOG_TMP" CHANGELOG.md

echo "正在检查 Go 代码和前端构建..."
go test ./...
if [[ -f web/package.json ]]; then
  NPM_BIN="${NPM_BIN:-npm}"
  if ! "$NPM_BIN" --version >/dev/null 2>&1; then
    for candidate in /opt/homebrew/bin/npm /usr/local/bin/npm; do
      if [[ -x "$candidate" ]] && "$candidate" --version >/dev/null 2>&1; then
        NPM_BIN="$candidate"
        break
      fi
    done
  fi
  if ! "$NPM_BIN" --version >/dev/null 2>&1; then
    echo "找不到可用的 npm，请安装 Node.js 或通过 NPM_BIN 指定 npm 路径。" >&2
    exit 1
  fi
  "$NPM_BIN" install --prefix web
  "$NPM_BIN" run typecheck --prefix web
  "$NPM_BIN" run build --prefix web
fi

git add -A
git commit -m "chore: release $TAG"
git tag -a "$TAG" -m "Release $TAG"
git push origin "$CURRENT_BRANCH"
git push origin "$TAG"
echo "已发布 ${TAG}，GitHub Actions 将开始构建跨平台产物。"

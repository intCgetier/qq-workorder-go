#!/usr/bin/env bash
# 在服务器上跑：备份 SQLite + 附件/站点图，保留 7 天。
# 依赖：sqlite3（apt install sqlite3）
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"

STAMP="$(date +%Y%m%d-%H%M%S)"
mkdir -p backups

sqlite3 data/workorder.db ".backup 'backups/workorder-$STAMP.db'"
if [[ -d data/attachments || -d data/site ]]; then
  tar -czf "backups/assets-$STAMP.tar.gz" \
    $( [[ -d data/attachments ]] && echo data/attachments ) \
    $( [[ -d data/site ]] && echo data/site )
fi

find backups -type f -mtime +7 -delete
echo "backup done: backups/*-$STAMP.*"

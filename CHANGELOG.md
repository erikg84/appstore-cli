# Changelog — appstore-cli

> Reconstructed from git history on 2026-12-13.

## 2026-12-13

- **appctl**: add `published` command — live version + release date per store (`1eb25cc`).
- **appctl** `versions delete`: surface the API's refusal reasons and document the limits (`e0df7fa`).
- **appctl**: add guarded `versions delete`; clear error for apps without an ASC id (`7db003a`).
- **appctl**: register overheadview, weekend-playbook, rendergenie, task-helper apps; fix cabinet-doors Play package (`2152ca2`).

## 2026-07-02

- **appctl**: fix iOS analytics — avoid forbidden `analyticsReportRequests` GET_COLLECTION; use app-scoped analytics report request flow (`d0135f0`).

## 2026-06-18

- **browser-cli**: initial project under `Documents/browser-cli/` with page-interaction commands — `eval`, `dom-query`, `click`, `fill`, `type`, `scroll`, `snapshot` — plus search/open/read/crawl/history/login/doctor workflows (`b8d2009`).

## 2026-06-05

- **Initial commit**: `appctl` CLI + server (`core`/`cli`/`server` Go workspace) with Firebase integration (`7001609`).
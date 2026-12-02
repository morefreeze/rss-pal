# Frontend Page CI Implementation Plan

**Goal:** Run desktop and mobile browser checks before every Tencent deployment; failed checks must stop packaging and deployment.

**Architecture:** Playwright runs against the production Vite build with isolated, deterministic API fixtures. A reusable GitHub Actions workflow runs the existing frontend checks and three browser projects. Pull requests run it directly; the master deployment workflow calls it as a prerequisite.

**Tech Stack:** Playwright 1.65.2, Chromium, WebKit, TypeScript, GitHub Actions, Node 22.

User decision: failed PC/mobile page verification blocks deployment. Implementation, review, integration and deployment are authorized by the development workflow preferences.

- [x] Add pinned Playwright dependency, `playwright.config.ts`, `tsconfig.pages.json`, and `test:pages` scripts. Use a fresh preview server on port 4173, strict API fixtures, page-error checks and failure screenshots/traces.
- [x] Add login, article navigation, save/share, menu visibility/clickability, narrow-screen/landscape and public share scenarios under `frontend/e2e`. Check viewport bounds and hit targets, not just DOM visibility.
- [x] Run the menu regression against the previous broken menu implementation and confirm failure. Restore the current implementation and run all three browser projects with `npm run test:pages`.
- [x] Add `.github/workflows/frontend-page-ci.yml` for PRs, manual runs and reusable calls. Add a required validation job before `package` in `deploy-tencent.yml`. Upload browser artifacts even on failure; use no production credentials for page checks.
- [x] Document coverage, local commands and limitations in `docs/operations/frontend-page-ci.md`; ignore generated reports.
- [x] Run `npm ci`, `npm run check` and `npm run test:pages`; review changes and resolve findings.
- [ ] Run GitHub PR CI, integrate the tested change into master, and verify that the mainline deployment waits for successful page checks. Confirm deployed revision and health, preserving the root workspace's unrelated changes.

Local verification: clean `npm ci`; 1179 Vitest tests, 12 legacy tests and 21 browser tests passed. The old menu implementation failed the viewport regression as expected; the current component was restored. Independent review passed after adding private API authorization assertions and bottom-edge coverage.

---
name: playwright-verification
description: Verify browser-visible layout and user flows in uptime-app with Playwright MCP after implementing a change that affects either, including backend changes that affect browser behavior.
---

# Verify the App with Playwright MCP

1. Identify the affected routes, user flows and expected results from the task and the diff. Run the app locally. Start both projects with `npm run dev` from the repository root when the flow requires the Go API. Use an isolated browser context and local test data for flows that sign in or modify data.
2. Open the affected pages with the configured Playwright MCP server. Inspect the rendered layout at desktop and mobile widths when the change affects visible UI. Use screenshots for visual inspection and snapshots or DOM measurements to check the affected content for clipping, overlap and unintended horizontal scrolling. Compare with the supplied design when one is available.
3. Perform the changed actions through the UI and verify their visible results. Exercise relevant validation and error states and check that saved changes survive a reload when persistence is part of the task. Inspect the browser console and relevant network responses for unexpected errors. Use the running API for flows that rely on it.
4. Fix defects caused by the change and rerun the affected checks. Report the routes, viewport sizes, scenarios and observed results as browser verification. If Playwright MCP or a required service is unavailable, report the blocker and which checks remain unverified.

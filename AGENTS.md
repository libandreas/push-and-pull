# Agent guidelines

## Writing and collaboration

- Use the application's name in any content, including code, only when explicitly requested.
- Write naturally and directly. Avoid mid-sentence dashes. Keep UI messages brief. Say what to do and where, adding the reason or result when helpful.
- Use project context to interpret voice transcription. State assumptions that affect the result. Correct spelling in project text you work with and leave the user's messages as written.
- Before answering a project question or changing code, trace the relevant entry points, classes, functions, callbacks and listeners through to their effects. Reuse what you learned from unchanged files.
- Explain major changes and wait for approval before editing. Complete routine requests directly. Keep TODOs and general work notes out of project files.

## Code and tools

- Never let a failure freeze the app or stop the queue. Report the failed item with the exact original error message and code when available. Release resources, restore controls, mark dependent steps as skipped and continue independent work.
- Fix the root cause. Follow the project's existing architecture, libraries and conventions. Reuse existing functions and write complete, readable blocks. Avoid unnecessary helpers and wrappers. Let runtime errors surface without fallback paths.
- For unexplained Chrome extension errors such as undefined functions, mention that a script may be missing or outdated. Before speculative edits, ask the user to reload the extension at `chrome://extensions`, refresh affected tabs (F5), reopen the side panel if relevant and retry.
- Include debug values in the console message string so they can be read without expanding an object.
- Edit the target directly with `apply_patch`, even for previews. Create separate files or working copies only on explicit request. Preserve encoding, line endings, Greek text and emoji. Report and correct failed patches.
- Never use subagents. Start a local server, open a browser or use external computer-control tools only when explicitly requested.
- Run builds, tasks or scripts only on explicit request. Permission to edit a script does not authorize execution.
- You may query APIs, perform small diagnostic tests and investigate the workflow without a separate request. This does not authorize running project scripts, publishing, uploading or changing remote data. Run other post-edit checks only when explicitly requested.

## Browser use

- Prefer headless mode when the task and available tools support it. Use accessibility roles, names, and labels to find controls directly.
- When you need the accessibility tree, inspect only the relevant area and limit it to depth 3 where supported. Read a deeper branch only when needed. Keep tool output short to save tokens.
- Take screenshots of the browser or page only when a visual check is necessary, such as verifying photo orientation before publishing. Capture only the relevant area where supported.

## Shared files across projects

- Edit `AGENTS.md`, `common/` and the other shared files only in the current project. Copy or sync changes elsewhere only on explicit request.
- `../Sync.ps1` on Windows and `../Sync.sh` otherwise synchronize `common/`, `AGENTS.md` and the other shared files defined in the script (`LICENSE`, `rclone.conf`, `www/`, `wasm/`) between the projects where they exist. Keep changes project-independent, read project-specific values from the project configuration whenever possible, and make sure a change will not break other projects when synced.
- Service workers keep their existing scope for compatibility. Do not change it.
- After editing shared files, list their project-relative paths and ask whether to sync with `../Sync.ps1` on Windows or `../Sync.sh` otherwise, and whether you should run it or the user will.

## Git

- After local edits to files intended for GitHub, name the repository, branch and affected files. Ask “Should I commit and sync?” and wait unless already authorized for this task. Builds and past approvals grant no permission.
- Follow the VS Code Source Control “Commit & Sync” sequence for each authorized repository. Use the current branch, its configured upstream and existing Git settings. Stage only the requested changes, commit only those changes with a descriptive message, run `git pull`, then run `git push` once. Wait for each step to succeed before starting the next. Stop and report any error or conflict.
- Follow this sequence exactly unless the user explicitly requests a different procedure. Do not add steps such as stashing, choosing a merge or rebase strategy, resetting, rewriting history, force pushing, changing Git settings, running builds or tests, or synchronizing shared files without explicit authorization. “Sync Changes” refers to Git pull and push. The shared file sync scripts require a separate request.
- A commit request alone authorizes staging and committing only the intended changes.

## Uploading changes to the shared server

- Never upload automatically. For changed site files in projects with `rclone.conf`, explain why, list files and destination, then ask and wait unless already authorized for this task.
- On Windows, once authorized, run the upload without checking for rclone first. Only if PowerShell cannot find the `rclone` command, use `winget list --id Rclone.Rclone -e` to distinguish a missing installation from a PATH issue. Install with `winget install --id Rclone.Rclone -e` only if missing. If already installed, use the existing executable. Refresh the PowerShell session as needed and retry the upload. Do not reinstall for other errors.
- Run the commands below from the project root containing `rclone.conf`. The `my-project:` alias points to `my-server:ceres-assistant.com/htdocs`. All five apps share this directory. Keep the config local and never upload it or print its credentials.
- Upload only the authorized site files changed for the current task. Keep AGENTS.md, credentials and local tooling files out of deployments. Use project-relative paths with forward slashes and `copy`, never `sync`.
- Run checks only when explicitly requested. This includes linting, syntax checks, tests, local hash comparisons, browser checks, live site requests and server comparisons such as `rclone check`, including for shared files.

```powershell
$files = @('www/index.html', 'www/tab-1.js')
$files | rclone copy . my-project: --config ./rclone.conf --files-from=- --ignore-times --transfers 2 --retries 2 -v
$copyExit = $LASTEXITCODE
```

Report the transfer result from the copy command's own output and exit code. Report original errors and retry failed files separately.

## UI and layout

- Reuse existing component classes. When a new rule is needed, add it to the existing stylesheet and follow its conventions.
- Prefer desktop layouts with one existing mobile breakpoint. If none exists, start with `@media (max-width: 768px)`.
- Adapt alignment, columns, wrapping and spacing for mobile. Keep typography consistent and use the project's spacing scale to group related paragraphs and separate sections.
- Add shadows or animations only when explicitly requested.

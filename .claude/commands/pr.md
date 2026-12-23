Prepare a pull request for MageBox: a feature or a fix, from branch to green CI. Follow these steps:

1. **Understand the change**: Read the issue or request, and the code it touches. Check it against the Vision in `CLAUDE.md`: is it for the broad Magento community (core) or workflow-specific (custom commands)? Does an existing tool already do it? If the scope or the approach is unclear, ask before writing code.

2. **Branch**: Start from an up-to-date `main` (`git fetch origin && git checkout -b <type>/<topic> origin/main`). Use `feature/` for new functionality and `fix/` for bug fixes, with a short kebab-case topic. Never commit to `main` directly.

3. **Implement**: Follow the code conventions in `CLAUDE.md`: return errors rather than panic, one file per CLI command in `cmd/magebox/`, shared logic in `internal/`. Look for siblings of what you change: the same table, branch or bug repeated in other files. Fix them in the same change, or name them in the PR as out of scope.

4. **Self-healing check**: For everything the change manages, ask what happens when it breaks, and whether `magebox start` (or first use) can repair it without the user knowing a fix exists. Detect state by behaviour (does the socket or port accept connections?), not by the presence of a file. An error message telling the user what to run is the fallback for when repair is impossible, such as no TTY for sudo.

5. **Tests**:
   - Unit tests, table-driven, next to the code.
   - For behaviour that involves real processes, services or packages, also test against the real thing: an opt-in integration test, or a section in `test/containers/run-tests.sh` run with `./test/containers/run-tests.sh <distro>` (ubuntu, fedora42, debian, archlinux, ...).
   - Never test against the developer's own MageBox: not the `magebox` Docker Compose project, not `~/.magebox`, not their running PHP-FPM masters. Use a scratch home directory and a separate Compose project name.
   - For a bug fix, check that the new test fails without the fix: revert the fix briefly and run it.

6. **Quality checks**: Run `make fmt`, `make lint` and `go test -race ./...`. All must pass.

7. **Docs**: Update the docs as `CLAUDE.md` requires: `vitepress/reference/commands.md` for commands and flags, `vitepress/reference/config-options.md` for every config field, the relevant guide for changed behaviour, and `docs/` for design notes on larger changes. Outdated docs are a bug.

8. **Review your own diff**: Read `git diff origin/main...` as a reviewer would. Check naming and error messages against the surrounding code, look for leftovers (debug output, dead code, unused parameters), and for gaps: platforms (macOS, Debian/Ubuntu, Fedora, Arch), project types (magento, laravel, wordpress), isolated PHP-FPM, upgrades from an existing installation.

9. **Commit**: Imperative mood, a subject under 72 characters, and a body explaining why. Reference the issue (`Refs #N`). Group related changes; separate unrelated ones.

10. **Open the PR**: Push the branch and run `gh pr create --base main`, with a body following `.github/pull_request_template.md`: the problem, what changed and why this approach, behaviour changes for users, trade-offs and what is out of scope, the tests actually run with their results, and the docs updated. Use `Closes #N` only when the PR fully resolves the issue.

11. **CI**: Watch the checks with `gh pr checks <number> --watch`. Fix failures at the root rather than retrying. Do NOT merge unless the maintainer asks; releases go through `/release`.

12. **Summarize**: The PR link, what changed, the tests and their results, and anything left open.

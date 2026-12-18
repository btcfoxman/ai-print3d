# Repository Guidelines

## Project Structure

The `ai-print3d` workspace has no source files or build configuration yet. Unless the chosen framework specifies a layout, put application code in `src/`, automated tests in `tests/`, and reusable assets in `assets/`. Keep small model files used only by tests in `tests/fixtures/`. Exclude generated exports and local build output from version control.

## Development, Build, and Deployment

No local setup, run, build, or test commands are defined yet. When adding the first runnable component, document the required tool versions and exact commands in `README.md`. Verify them from a clean checkout.

Use GitHub Actions runners for builds, tests, and artifact publication. Deploy prebuilt artifacts to `3.5 pre` and run lightweight health checks there. Never build or install build dependencies on that host. Preserve artifact verification and a rollback path.

## Coding Style and Naming

Follow the selected language's standard formatter and indentation rules. Add formatter and linter configuration alongside the first source files. Use descriptive names that make measurement units explicit, such as `layer_height_mm` in languages that use snake case.

## Testing

No test framework or coverage threshold is configured. Choose a framework suited to the first implementation and document how to run one test and the full suite. Name tests after observable behavior, such as `rejects_empty_mesh`. Include a regression test with each bug fix.

## Commits and Pull Requests

This workspace has no Git history to establish a commit convention. Start with short, imperative subjects such as `Validate mesh dimensions before export`.

Describe the change, link related issues when available, and list the checks you ran. For visual changes, include before-and-after screenshots using the same model and camera angle.

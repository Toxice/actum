# Actum for VS Code

Syntax detection, syntax highlighting, and language configuration for [Actum](https://github.com/Toxice/actum) (`.act`) files.

`.act` files show the Actum icon when the active file icon theme has no icon of its own for them.

> **Note:** This extension provides TextMate syntax highlighting and editor language configuration (comments, bracket matching, auto-closing pairs, indentation, and folding) only. There is no Language Server Protocol (LSP) integration yet; run `actum check` and `actum test` from the terminal for type checking, permission checks, and tests.

## Try it locally (Extension Development Host)

1. Open `editors/vscode` in VS Code.
2. Press **F5** to launch an Extension Development Host window with the extension loaded.
3. Open any `.act` file (for example, files under `examples/`).

## Manual local install

Copy or symlink `editors/vscode` into your VS Code extensions directory:

- **macOS / Linux:** `~/.vscode/extensions/toxice.actum-0.2.0`
- **Windows:** `%USERPROFILE%\.vscode\extensions\toxice.actum-0.2.0`

Restart or reload VS Code (`Developer: Reload Window`).

## Package a `.vsix`

```sh
cd editors/vscode
npx @vscode/vsce package
```

Install the generated `actum-0.2.0.vsix` via **Extensions: Install from VSIX...** in VS Code or `code --install-extension actum-0.2.0.vsix`.

<img src="assets/icon.png" alt="" width="96" align="right">

# Leetal

Learn data structures and algorithms by watching them run. Leetal steps through real Python and C# programs, line by line, and draws what happens to the data.

![The sandbox, showing a breadth-first search step by step](docs/screenshot.png)

- **Learn:** short lessons with something to read, a demo to watch and an exercise to solve. There are three so far: arrays, linked lists, and trees with recursion.
- **Sandbox:** write or paste any small program and watch arrays, matrices, linked lists, trees, graphs, sets, maps and recursive calls change as it runs.
- **AI tutor (optional):** connect your own account to get hints, explanations and new exercises.

## Getting started

You need [Go](https://go.dev/dl/) 1.27 or newer, a C compiler, and the graphics headers listed in [Fyne's guide](https://docs.fyne.io/started/). Then:

```sh
go run .
```

The first build can take a few minutes because Fyne contains C code.

Leetal runs programs with the tools on your computer, so install the ones you want to use:

| To run | Install |
|---|---|
| Python | Python 3.8 or newer |
| C# | .NET SDK 8 or newer |
| Anything, in a sandbox (Linux) | bubblewrap |

Settings shows what was found.

To make an installable package, run `go install fyne.io/tools/cmd/fyne@latest` once and then `fyne package`.

Leetal is developed on Linux. The code for Windows and macOS is there, but has not been tried yet.

### Shortcuts

| Keys | Action |
|---|---|
| Ctrl+Enter | Run, or stop |
| Alt+← and Alt+→ | Previous and next step |

## Connecting an AI

Open Settings, choose a service and paste an API key. Claude, ChatGPT, Gemini and Mistral are supported, and so is any server that speaks OpenAI's chat format, such as Ollama. You pay the service directly.

- Your key is stored in the system's keychain. Without a keychain it is only remembered until you close Leetal. It is never written to a file.
- When you ask the tutor something, it sends your question, the code and results on screen, and the conversation so far. Nothing is sent until you ask.
- An exercise written by an AI is only added once its solution passes its own tests and its starting code does not.

## How programs are contained

Every program has a time limit of 10 seconds and is recorded for at most 2000 steps.

On Linux with bubblewrap, programs also have no network, cannot see your home folder and cannot change files. Elsewhere there is no such protection: only run code you trust. Leetal then asks before it runs anything written by an AI.

## Adding a lesson

A lesson is one YAML file in [internal/lesson/content](internal/lesson/content), and the number in its name sets the order. Copy an existing one to start. It needs a text, a demo, and exercises with starting code, a solution and tests, each in both languages.

Check it with:

```sh
go test ./internal/lesson
```

This runs every demo and every solution, and makes sure that the starting code does not already pass.

## How it works

1. `runner` runs the program with a tracer that writes down all variables and objects at every step. Python uses `sys.settrace`. C# is rewritten with Roslyn, the compiler in the .NET SDK, so nothing has to be downloaded.
2. `trace` is the format of that recording. It is the same for both languages.
3. `viz` recognises what the data is, such as a list, a tree or a graph, and draws each step.
4. `ui` puts it together with the `editor`, the lessons and the tutor.

| Folder in `internal` | Contents |
|---|---|
| `runner`, `trace` | Running, sandboxing and recording programs |
| `viz` | Turning a recording into pictures |
| `editor` | The code editor |
| `lesson` | The course |
| `ai`, `tutor` | AI services, and what Leetal asks them |
| `store` | Progress, drafts and settings |
| `ui`, `style` | Pages, colours and theme |

To add a language, write a tracer that produces the same recording and add it to `runner`.

### Known limits

- C# lambdas, iterators, async methods and property accessors run normally, but are not shown step by step.
- Programs cannot read input from the keyboard.

Run all tests with `go test ./...`. Tests that need Python, .NET or bubblewrap are skipped when those are missing.

## License

See [LICENSE](LICENSE).

"""Runs a learner's program and reports what it does, one JSON object per line.

Usage: tracer.py request.json

The request holds {"mode": "trace"|"check", "code", "call", "cases", "maxSteps"}.
The record format is documented in internal/trace/trace.go.
"""
import ast
import collections
import enum
import io
import json
import os
import sys
import traceback

USER = "<leetal>"
MAX_ITEMS = 64
MAX_OBJECTS = 250
MAX_DEPTH = 200
MAX_OUTPUT = 100_000
MAX_MEMORY = 1 << 30
PRIMITIVE = (bool, int, float, complex, str, bytes, type(None), range, enum.Enum)
HIDDEN = (type, type(sys), type(lambda: 0), type(len), type([].append), classmethod, staticmethod, property)

real_out = sys.stdout


def emit(**record):
    # Flushed every time, so that a run killed by the time limit keeps its steps.
    real_out.write(json.dumps(record, separators=(",", ":")) + "\n")
    real_out.flush()


def stop(**record):
    """Report and leave at once, so that user code cannot catch it and carry on."""
    emit(**record)
    os._exit(0)


class Output(io.TextIOBase):
    """Collects printed text so that it can be attached to the step it came from."""

    def __init__(self):
        self.parts, self.size = [], 0

    def writable(self):
        return True

    def write(self, text):
        if self.size < MAX_OUTPUT:
            self.parts.append(text[: MAX_OUTPUT - self.size])
        self.size += len(text)
        return len(text)

    def take(self):
        text, self.parts = "".join(self.parts), []
        return text


def short(text, limit=80):
    return text if len(text) <= limit else text[: limit - 1] + "…"


def type_name(value):
    return type(value).__name__


def is_user_object(value):
    return type(value).__module__ == "__main__"


def is_container(value):
    return isinstance(value, (list, tuple, dict, set, frozenset, collections.deque))


class Encoder:
    """Turns live objects into records. Ids stay the same for the whole run."""

    def __init__(self):
        self.ids = {}  # id(obj) -> (number, obj); holding obj keeps id() unique

    def number(self, value):
        known = self.ids.get(id(value))
        if known is None:
            known = self.ids[id(value)] = (len(self.ids) + 1, value)
        return known[0]

    def value(self, value, queue, nested=False):
        if isinstance(value, PRIMITIVE):
            text = str(value) if isinstance(value, enum.Enum) else repr(value)
            return {"t": type_name(value), "v": short(text)}
        # A small tuple inside another structure reads best as one value: (3, 'a').
        if nested and type(value) is tuple and len(value) <= 4 and all(isinstance(v, PRIMITIVE) for v in value):
            return {"t": "tuple", "v": short(repr(value))}
        if is_container(value) or is_user_object(value):
            queue.append(value)
            return {"t": type_name(value), "r": self.number(value)}
        try:
            text = repr(value)
        except Exception:
            text = "<" + type_name(value) + ">"
        return {"t": type_name(value), "v": short(text)}

    def fields(self, value):
        found = {}
        for cls in reversed(type(value).__mro__):
            slots = cls.__dict__.get("__slots__", ())
            for name in (slots,) if isinstance(slots, str) else slots:
                if hasattr(value, name):
                    found[name] = getattr(value, name)
        found.update(getattr(value, "__dict__", {}))
        return [(k, v) for k, v in found.items() if not k.startswith("__") and not isinstance(v, HIDDEN)]

    def object(self, value, queue):
        record = {"id": self.number(value), "t": type_name(value)}
        if isinstance(value, dict):
            pairs = list(value.items())
            record["k"] = "map"
            record["pairs"] = [
                {"k": self.value(k, queue, True), "v": self.value(v, queue, True)} for k, v in pairs[:MAX_ITEMS]
            ]
            size = len(pairs)
        elif is_container(value):
            items = list(value)
            if isinstance(value, (set, frozenset)):
                record["k"] = "set"
                try:
                    items.sort()
                except TypeError:
                    items.sort(key=repr)
            else:
                record["k"] = "list"
            record["items"] = [self.value(v, queue, True) for v in items[:MAX_ITEMS]]
            size = len(items)
        else:
            fields = self.fields(value)
            record["k"] = "object"
            record["fields"] = [{"n": k, "v": self.value(v, queue, True)} for k, v in fields[:MAX_ITEMS]]
            size = len(fields)
        if size > MAX_ITEMS:
            record["more"] = size - MAX_ITEMS
        return record

    def heap(self, queue):
        seen, records = set(), []
        queue = collections.deque(queue)
        while queue and len(records) < MAX_OBJECTS:
            value = queue.popleft()
            if id(value) not in seen:
                seen.add(id(value))
                records.append(self.object(value, queue))
        return records


def dull_lines(tree):
    """Lines that only define or import something; stepping on them is noise."""
    lines = set()
    for node in ast.walk(tree):
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):
            lines.add(node.lineno)
            lines.update(d.lineno for d in node.decorator_list)
        elif isinstance(node, (ast.Import, ast.ImportFrom)):
            lines.add(node.lineno)
        elif isinstance(node, ast.Expr) and isinstance(node.value, ast.Constant):
            lines.update(range(node.lineno, node.end_lineno + 1))
    return lines


def plain_constructors(tree):
    """First lines of __init__ methods that only store values in self."""

    def stores(node):
        targets = node.targets if isinstance(node, ast.Assign) else [getattr(node, "target", None)]
        return (
            isinstance(node, (ast.Assign, ast.AnnAssign))
            and all(isinstance(t, ast.Attribute) for t in targets)
            and not any(isinstance(n, ast.Call) for n in ast.walk(node))
        )

    return {
        node.lineno
        for node in ast.walk(tree)
        if isinstance(node, ast.FunctionDef) and node.name == "__init__" and all(stores(n) for n in node.body)
    }


class Tracer:
    def __init__(self, tree, output, max_steps, calls_after):
        self.skip = dull_lines(tree)
        self.quiet = plain_constructors(tree)
        self.calls_after = calls_after  # the module ending is not the end of the run
        self.output = output
        self.left = max_steps
        self.encoder = Encoder()
        self.calls = {}  # id(frame) -> (number, frame)
        self.count = 0
        self.raising = None

    def wants(self, frame):
        code = frame.f_code
        if code.co_filename != USER:
            return False
        if code.co_name == "<module>":
            return True
        # Comprehensions, lambdas and class bodies are part of the line they are on.
        if code.co_name.startswith("<") or not code.co_flags & 1:
            return False
        return not (code.co_name == "__init__" and code.co_firstlineno in self.quiet)

    def stack(self, frame):
        frames = []
        while frame is not None:
            if self.wants(frame):
                frames.append(frame)
            frame = frame.f_back
        return frames[::-1]

    def record(self, frame, event, ret=None):
        queue, stack = [], []
        frames = self.stack(frame)
        if len(frames) > MAX_DEPTH:
            stop(
                k="problem",
                line=frame.f_lineno,
                msg=f"{frame.f_code.co_name} has called itself {MAX_DEPTH} levels deep. "
                "Is there a base case that stops the recursion?",
            )
        for f in frames:
            known = self.calls.get(id(f))
            if known is None or known[1] is not f:
                self.count += 1
                known = self.calls[id(f)] = (self.count, f)
            module = f.f_code.co_name == "<module>"
            variables = [
                {"n": name, "v": self.encoder.value(value, queue)}
                for name, value in list(f.f_locals.items())
                if not (name.startswith("__") or isinstance(value, HIDDEN))
            ]
            stack.append({"id": known[0], "fn": "main" if module else f.f_code.co_name, "line": f.f_lineno, "vars": variables})
        record = {"k": "step", "ev": event, "line": frame.f_lineno, "stack": stack}
        if event == "return":
            record["ret"] = self.encoder.value(ret, queue)
        record["heap"] = self.encoder.heap(queue)
        record["out"] = self.output.take()
        emit(**record)
        self.left -= 1
        if self.left <= 0:
            stop(k="limit")

    def __call__(self, frame, event, arg):
        if not self.wants(frame):
            return None
        module = frame.f_code.co_name == "<module>"
        if event == "call":
            self.raising = None
            if not module:
                self.record(frame, "call")
        elif event == "line":
            self.raising = None
            if frame.f_lineno not in self.skip:
                self.record(frame, "line")
        elif event == "exception":
            # The same exception is reported again in every caller it passes through.
            if self.raising is not arg[1] and not issubclass(arg[0], (StopIteration, GeneratorExit)):
                self.record(frame, "raise")
            self.raising = arg[1]
        elif event == "return" and self.raising is None and not (module and self.calls_after):
            self.record(frame, "end" if module else "return", arg)
        return self


def describe(error):
    if isinstance(error, EOFError):
        return "input() is not available here. Put the value in a variable instead."
    text = str(error)
    return type(error).__name__ + (": " + text if text else "")


def user_line(error):
    lines = [f.lineno for f in traceback.extract_tb(error.__traceback__) if f.filename == USER]
    return lines[-1] if lines else 0


def load(code):
    try:
        tree = ast.parse(code, USER)
        return tree, compile(tree, USER, "exec")
    except SyntaxError as error:
        stop(k="problem", line=error.lineno or 0, msg=type(error).__name__ + ": " + error.msg)


def trace(request, output, scope):
    tree, program = load(request["code"])
    tracer = Tracer(tree, output, request["maxSteps"], bool(request.get("call")))
    try:
        sys.settrace(tracer)
        exec(program, scope)
        if request.get("call"):
            exec(compile(request["call"], "<call>", "exec"), scope)
    except SystemExit:
        pass
    except BaseException as error:
        sys.settrace(None)
        emit(k="problem", line=user_line(error), msg=describe(error))
    finally:
        sys.settrace(None)
    emit(k="output", out=output.take())


def same(got, want):
    if isinstance(got, (list, tuple)) and isinstance(want, (list, tuple)):
        return len(got) == len(want) and all(same(a, b) for a, b in zip(got, want))
    return bool(got == want)


def check(request, output, scope):
    _, program = load(request["code"])
    try:
        exec(program, scope)
    except SystemExit:
        pass
    except BaseException as error:
        stop(k="problem", line=user_line(error), msg=describe(error))
    output.take()
    for i, case in enumerate(request["cases"]):
        record = {"k": "case", "i": i, "ok": False, "got": "", "want": "", "err": ""}
        try:
            want = eval(case["want"], scope)
            record["want"] = short(repr(want), 400)
            got = eval(case["call"], scope)
            record["got"] = short(repr(got), 400)
            record["ok"] = same(got, want)
        except BaseException as error:
            line = user_line(error)
            record["err"] = describe(error) + (f" (line {line})" if line else "")
        record["out"] = output.take()
        emit(**record)


def limit_memory():
    try:
        import resource

        resource.setrlimit(resource.RLIMIT_AS, (MAX_MEMORY, MAX_MEMORY))
    except (ImportError, ValueError, OSError):
        pass  # not available on this system


def main():
    with open(sys.argv[1], encoding="utf-8") as file:
        request = json.load(file)
    limit_memory()
    output = Output()
    sys.stdout = output
    # Classes defined by the learner get this module name; see is_user_object.
    scope = {"__name__": "__main__", "__builtins__": __builtins__}
    (trace if request["mode"] == "trace" else check)(request, output, scope)


if __name__ == "__main__":
    main()

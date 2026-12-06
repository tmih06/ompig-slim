import re
import sys
import threading

MAX = 2**63 - 1
MIN = -2**63
KEYWORDS = set("let fn return if else while for in break continue defer throw try catch true false nil".split())
TOKEN = re.compile(r'(?P<space>[ \t\r]+|#[^\n]*)|(?P<nl>\n)|(?P<int>[0-9]+)|(?P<name>[A-Za-z_][A-Za-z0-9_]*)|'
                   r'(?P<string>"(?:\\[nt"\\]|[^"\\\n])*")|(?P<op>\|\||&&|==|!=|<=|>=|[-+*/%!<>=(){}\[\],;:])')


class Syntax(Exception):
    def __init__(self, line):
        self.line = line


class Err(Exception):
    def __init__(self, value, line):
        self.value = value
        self.line = line


class Brk(Exception):
    pass


class Cont(Exception):
    pass


class Ret(Exception):
    def __init__(self, value):
        self.value = value


def lex(source):
    tokens, line, position = [], 1, 0
    while position < len(source):
        match = TOKEN.match(source, position)
        if not match:
            # Deferred so that an earlier parse error wins.
            tokens.append(("bad", None, line))
            break
        position = match.end()
        kind, text = match.lastgroup, match.group()
        if kind == "nl":
            line += 1
        elif kind == "space":
            continue
        elif kind == "int":
            tokens.append(("int", int(text), line) if int(text) <= MAX else ("bad", None, line))
        elif kind == "name":
            tokens.append((text if text in KEYWORDS else "name", text, line))
        elif kind == "string":
            escapes = {"n": "\n", "t": "\t", '"': '"', "\\": "\\"}
            tokens.append(("str", re.sub(r"\\(.)", lambda m: escapes[m[1]], text[1:-1]), line))
        else:
            tokens.append((text, text, line))
    last = tokens[-1][2] if tokens else 1
    tokens.append(("eof", None, last))
    return tokens


class Parser:
    def __init__(self, tokens):
        self.tokens = tokens
        self.i = 0
        self.loops = 0
        self.functions = 0

    def peek(self, offset=0):
        return self.tokens[min(self.i + offset, len(self.tokens) - 1)][0]

    def take(self, kind=None):
        token = self.tokens[self.i]
        if token[0] == "bad" or (kind and token[0] != kind) or (not kind and token[0] == "eof"):
            raise Syntax(token[2])
        self.i += 1
        return token

    def accept(self, kind):
        if self.peek() == kind:
            return self.take()
        return None

    def fail(self):
        raise Syntax(self.tokens[self.i][2])

    def program(self):
        out = []
        while self.peek() != "eof":
            out.append(self.statement())
        return out

    def block(self):
        self.take("{")
        out = []
        while self.peek() != "}":
            out.append(self.statement())
        self.take("}")
        return out

    def loop_body(self):
        self.loops += 1
        body = self.block()
        self.loops -= 1
        return body

    def function(self, name):
        self.take("(")
        params = []
        if self.peek() != ")":
            while True:
                token = self.take("name")
                if token[1] in params:
                    raise Syntax(token[2])
                params.append(token[1])
                if not self.accept(","):
                    break
        self.take(")")
        saved, self.loops = self.loops, 0
        self.functions += 1
        body = self.block()
        self.functions -= 1
        self.loops = saved
        return ("fn", name, params, body)

    def statement(self):
        kind, line = self.peek(), self.tokens[self.i][2]
        if kind == "let":
            self.take()
            name = self.take("name")[1]
            self.take("=")
            value = self.expr()
            self.take(";")
            return ("let", line, name, value)
        if kind == "fn" and self.peek(1) == "name":
            self.take()
            name = self.take("name")[1]
            return ("let", line, name, self.function(name))
        if kind == "if":
            self.take()
            self.take("(")
            cond = self.expr()
            self.take(")")
            then = self.block()
            other = []
            if self.accept("else"):
                other = [self.statement()] if self.peek() == "if" else self.block()
            return ("if", line, cond, then, other)
        if kind == "while":
            self.take()
            self.take("(")
            cond = self.expr()
            self.take(")")
            return ("while", line, cond, self.loop_body())
        if kind == "for":
            self.take()
            self.take("(")
            name = self.take("name")[1]
            self.take("in")
            source = self.expr()
            self.take(")")
            return ("for", line, name, source, self.loop_body())
        if kind in ("break", "continue"):
            if not self.loops:
                self.fail()
            self.take()
            self.take(";")
            return (kind, line)
        if kind == "return":
            if not self.functions:
                self.fail()
            self.take()
            value = None if self.peek() == ";" else self.expr()
            self.take(";")
            return ("return", line, value)
        if kind == "defer":
            self.take()
            start = self.tokens[self.i][2]
            call = self.expr()
            if call[0] != "call":
                raise Syntax(start)
            self.take(";")
            return ("defer", line, call)
        if kind == "throw":
            self.take()
            value = self.expr()
            self.take(";")
            return ("throw", line, value)
        if kind == "try":
            self.take()
            body = self.block()
            self.take("catch")
            self.take("(")
            name = self.take("name")[1]
            self.take(")")
            return ("try", line, body, name, self.block())
        if kind == "{":
            return ("block", line, self.block())
        target = self.expr()
        if self.peek() == "=":
            if target[0] not in ("name", "index"):
                self.fail()
            self.take()
            value = self.expr()
            self.take(";")
            return ("assign", line, target, value)
        self.take(";")
        return ("expr", line, target)

    LEVELS = (("||",), ("&&",), ("==", "!="), ("<", "<=", ">", ">="), ("+", "-"), ("*", "/", "%"))

    def expr(self, level=0):
        if level == len(self.LEVELS):
            return self.unary()
        left = self.expr(level + 1)
        while self.peek() in self.LEVELS[level]:
            op, _, line = self.take()
            left = ("bin", line, op, left, self.expr(level + 1))
        return left

    def unary(self):
        if self.peek() in ("-", "!"):
            op, _, line = self.take()
            return ("unary", line, op, self.unary())
        node = self.primary()
        while True:
            if self.peek() == "(":
                line = self.take()[2]
                args = self.items(")", self.expr)
                node = ("call", line, node, args)
            elif self.peek() == "[":
                line = self.take()[2]
                key = self.expr()
                self.take("]")
                node = ("index", line, node, key)
            else:
                return node

    def items(self, closer, parse):
        out = []
        if self.peek() != closer:
            while True:
                out.append(parse())
                if not self.accept(","):
                    break
        self.take(closer)
        return out

    def pair(self):
        key = self.expr()
        self.take(":")
        return (key, self.expr())

    def primary(self):
        kind, value, line = self.tokens[self.i]
        if kind in ("int", "str"):
            self.take()
            return ("lit", value)
        if kind in ("true", "false", "nil"):
            self.take()
            return ("lit", {"true": True, "false": False, "nil": None}[kind])
        if kind == "name":
            self.take()
            return ("name", line, value)
        if kind == "(":
            self.take()
            node = self.expr()
            self.take(")")
            return node
        if kind == "[":
            self.take()
            return ("list", self.items("]", self.expr))
        if kind == "{":
            self.take()
            return ("map", line, self.items("}", self.pair))
        if kind == "fn":
            self.take()
            return self.function(None)
        self.fail()


class Scope:
    __slots__ = ("vars", "parent")

    def __init__(self, parent):
        self.vars = {}
        self.parent = parent

    def find(self, name):
        scope = self
        while scope is not None:
            if name in scope.vars:
                return scope
            scope = scope.parent
        return None


class Function:
    def __init__(self, name, params, body, scope):
        self.name, self.params, self.body, self.scope = name, params, body, scope


class Builtin:
    def __init__(self, name, arity, action):
        self.name, self.arity, self.action = name, arity, action


def type_name(value):
    if value is None:
        return "nil"
    return {bool: "bool", int: "int", str: "string", list: "list", dict: "map"}.get(type(value), "function")


def render(value, quoted=False, active=None):
    if value is None:
        return "nil"
    if value is True:
        return "true"
    if value is False:
        return "false"
    if type(value) is int:
        return str(value)
    if type(value) is str:
        if not quoted:
            return value
        return '"' + value.replace("\\", "\\\\").replace('"', '\\"').replace("\n", "\\n").replace("\t", "\\t") + '"'
    if type(value) in (list, dict):
        active = set() if active is None else active
        if id(value) in active:
            return "[...]" if type(value) is list else "{...}"
        active.add(id(value))
        if type(value) is list:
            text = "[" + ", ".join(render(item, True, active) for item in value) + "]"
        else:
            text = "{" + ", ".join(render(k, True) + ": " + render(v, True, active) for k, v in value.items()) + "}"
        active.discard(id(value))
        return text
    return f"<fn {value.name}>" if value.name else "<fn>"


def equal(a, b):
    if type(a) is not type(b):
        return False
    if type(a) is list:
        return len(a) == len(b) and all(map(equal, a, b))
    if type(a) is dict:
        return a.keys() == b.keys() and all(equal(v, b[k]) for k, v in a.items())
    return a == b


def wrap(value):
    return value if MIN <= value <= MAX else (value + 2**63) % 2**64 - 2**63


class Interpreter:
    def __init__(self, out):
        self.out = out
        self.depth = 0
        self.deferred = []

    def builtins(self):
        scope = Scope(None)

        def want(value, kind, line):
            if type(value) is not kind:
                raise Err("type error", line)
            return value

        def length(args, line):
            if type(args[0]) not in (str, list, dict):
                raise Err("type error", line)
            return len(args[0])

        def to_int(args, line):
            text = want(args[0], str, line)
            if re.fullmatch(r"-?[0-9]+", text) and len(text.lstrip("-0")) < 25 and MIN <= int(text) <= MAX:
                return int(text)
            raise Err("invalid integer: " + text, line)

        def pop(args, line):
            items = want(args[0], list, line)
            if not items:
                raise Err("empty list", line)
            return items.pop()

        def has(args, line):
            return want(args[1], str, line) in want(args[0], dict, line)

        def delete(args, line):
            table, key = want(args[0], dict, line), want(args[1], str, line)
            return table.pop(key, self) is not self

        def span(args, line):
            for value in args:
                want(value, int, line)
            return list(range(*args))

        table = [("print", None, lambda a, l: self.out.write(" ".join(map(render, a)) + "\n") and None),
                 ("len", (1,), length), ("str", (1,), lambda a, l: render(a[0])), ("int", (1,), to_int),
                 ("push", (2,), lambda a, l: want(a[0], list, l).append(a[1])), ("pop", (1,), pop),
                 ("keys", (1,), lambda a, l: list(want(a[0], dict, l))), ("has", (2,), has), ("del", (2,), delete),
                 ("range", (1, 2), span), ("type", (1,), lambda a, l: type_name(a[0]))]
        for name, arity, action in table:
            scope.vars[name] = Builtin(name, arity, action)
        return scope

    def prepare(self, node, scope):
        _, line, callee, args = node
        function = self.eval(callee, scope)
        values = [self.eval(arg, scope) for arg in args]
        if isinstance(function, Function):
            if len(values) != len(function.params):
                raise Err(f"wrong argument count: expected {len(function.params)}, got {len(values)}", line)
        elif isinstance(function, Builtin):
            if function.arity and len(values) not in function.arity:
                raise Err(f"wrong argument count: expected {max(function.arity)}, got {len(values)}", line)
        else:
            raise Err("not a function", line)
        return function, values, line

    def invoke(self, function, values, line):
        if isinstance(function, Builtin):
            return function.action(values, line)
        if self.depth >= 10000:
            raise Err("stack overflow", line)
        self.depth += 1
        scope = Scope(function.scope)
        scope.vars.update(zip(function.params, values))
        self.deferred.append([])
        try:
            try:
                for statement in function.body:
                    self.exec(statement, scope)
                result = None
            except Ret as signal:
                result = signal.value
            except Err:
                self.unwind()
                raise
            self.unwind()
            return result
        finally:
            self.depth -= 1

    def unwind(self):
        pending = self.deferred.pop()
        failure = None
        while pending:
            try:
                self.invoke(*pending.pop())
            except Err as error:
                failure = error
        if failure:
            raise failure

    def block(self, body, scope):
        for statement in body:
            self.exec(statement, scope)

    def declare(self, scope, name, value, line):
        if name in scope.vars:
            raise Err("already declared: " + name, line)
        scope.vars[name] = value

    def exec(self, node, scope):
        kind = node[0]
        if kind == "expr":
            self.eval(node[2], scope)
        elif kind == "assign":
            _, _, target, expr = node
            if target[0] == "name":
                value = self.eval(expr, scope)
                owner = scope.find(target[2])
                if owner is None:
                    raise Err("undefined variable: " + target[2], target[1])
                owner.vars[target[2]] = value
            else:
                container = self.eval(target[2], scope)
                key = self.eval(target[3], scope)
                value = self.eval(expr, scope)
                line = target[1]
                if type(container) is list and type(key) is int:
                    if not 0 <= key < len(container):
                        raise Err("index out of range", line)
                    container[key] = value
                elif type(container) is dict and type(key) is str:
                    container[key] = value
                else:
                    raise Err("type error", line)
        elif kind == "let":
            self.declare(scope, node[2], self.eval(node[3], scope), node[1])
        elif kind == "if":
            value = self.eval(node[2], scope)
            self.block(node[3] if value is not None and value is not False else node[4], Scope(scope))
        elif kind == "while":
            while True:
                value = self.eval(node[2], scope)
                if value is None or value is False:
                    break
                try:
                    self.block(node[3], Scope(scope))
                except Brk:
                    break
                except Cont:
                    pass
        elif kind == "for":
            source = self.eval(node[3], scope)
            if type(source) not in (list, dict, str):
                raise Err("type error", node[1])
            for item in list(source):
                inner = Scope(scope)
                inner.vars[node[2]] = item
                try:
                    self.block(node[4], Scope(inner))
                except Brk:
                    break
                except Cont:
                    pass
        elif kind == "return":
            raise Ret(None if node[2] is None else self.eval(node[2], scope))
        elif kind == "break":
            raise Brk()
        elif kind == "continue":
            raise Cont()
        elif kind == "block":
            self.block(node[2], Scope(scope))
        elif kind == "defer":
            self.deferred[-1].append(self.prepare(node[2], scope))
        elif kind == "throw":
            raise Err(self.eval(node[2], scope), node[1])
        elif kind == "try":
            try:
                self.block(node[2], Scope(scope))
            except Err as error:
                inner = Scope(scope)
                inner.vars[node[3]] = error.value
                self.block(node[4], Scope(inner))

    def eval(self, node, scope):
        kind = node[0]
        if kind == "lit":
            return node[1]
        if kind == "name":
            owner = scope.find(node[2])
            if owner is None:
                raise Err("undefined variable: " + node[2], node[1])
            return owner.vars[node[2]]
        if kind == "bin":
            _, line, op, left, right = node
            a = self.eval(left, scope)
            if op == "||":
                return a if a is not None and a is not False else self.eval(right, scope)
            if op == "&&":
                return self.eval(right, scope) if a is not None and a is not False else a
            b = self.eval(right, scope)
            if op == "==":
                return equal(a, b)
            if op == "!=":
                return not equal(a, b)
            kinds = (type(a), type(b))
            if op == "+" and kinds in ((str, str), (list, list)):
                return a + b
            if op in ("<", "<=", ">", ">="):
                if kinds not in ((int, int), (str, str)):
                    raise Err("type error", line)
                return {"<": a < b, "<=": a <= b, ">": a > b, ">=": a >= b}[op]
            if kinds != (int, int):
                raise Err("type error", line)
            if op == "+":
                return wrap(a + b)
            if op == "-":
                return wrap(a - b)
            if op == "*":
                return wrap(a * b)
            if b == 0:
                raise Err("division by zero", line)
            quotient = abs(a) // abs(b)
            if (a < 0) != (b < 0):
                quotient = -quotient
            return wrap(quotient if op == "/" else a - b * quotient)
        if kind == "call":
            # A plain call keeps deep Mica recursion off the C stack.
            function, values, line = self.prepare(node, scope)
            return self.invoke(function, values, line)
        if kind == "index":
            _, line, base, key_node = node
            container = self.eval(base, scope)
            key = self.eval(key_node, scope)
            if type(container) in (list, str) and type(key) is int:
                if not 0 <= key < len(container):
                    raise Err("index out of range", line)
                return container[key]
            if type(container) is dict and type(key) is str:
                if key not in container:
                    raise Err("missing key: " + key, line)
                return container[key]
            raise Err("type error", line)
        if kind == "unary":
            _, line, op, operand = node
            value = self.eval(operand, scope)
            if op == "!":
                return value is None or value is False
            if type(value) is not int:
                raise Err("type error", line)
            return wrap(-value)
        if kind == "list":
            return [self.eval(item, scope) for item in node[1]]
        if kind == "map":
            table = {}
            for key_node, value_node in node[2]:
                key = self.eval(key_node, scope)
                value = self.eval(value_node, scope)
                if type(key) is not str:
                    raise Err("type error", node[1])
                table[key] = value
            return table
        if kind == "fn":
            return Function(node[1], node[2], node[3], scope)
        raise AssertionError(kind)


def run(source, out):
    try:
        program = Parser(lex(source)).program()
    except Syntax as error:
        out.write(f"syntax error at line {error.line}\n")
        return 1
    interpreter = Interpreter(out)
    scope = Scope(interpreter.builtins())
    interpreter.deferred.append([])
    try:
        try:
            interpreter.block(program, scope)
        except Err:
            interpreter.unwind()
            raise
        interpreter.unwind()
    except Err as error:
        out.write(f"uncaught error at line {error.line}: {render(error.value)}\n")
        return 1
    return 0


def main():
    with open(sys.argv[1], encoding="utf-8") as handle:
        source = handle.read()
    sys.setrecursionlimit(400000)
    threading.stack_size(512 * 1024 * 1024)
    result = []
    thread = threading.Thread(target=lambda: result.append(run(source, sys.stdout)))
    thread.start()
    thread.join()
    sys.exit(result[0] if result else 70)


if __name__ == "__main__":
    main()

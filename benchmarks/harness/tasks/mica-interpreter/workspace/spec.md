# The Mica language

Implement an interpreter. `python3 mica.py program.mica` runs the program,
writes its output to stdout and exits 0, or exits 1 as described under Errors.
Nothing may be written to stderr.

## Lexis

`#` starts a comment to end of line. Identifiers are `[A-Za-z_][A-Za-z0-9_]*`.
Keywords: `let fn return if else while for in break continue defer throw try
catch true false nil`. Integer literals are decimal digits and must be at most
9223372036854775807. String literals use double quotes with escapes `\n \t \"
\\` only, and cannot contain a raw newline. Any other escape or character is a
syntax error.

## Grammar

    program    = statement*
    statement  = "let" NAME "=" expr ";"
               | "fn" NAME "(" params ")" block
               | "if" "(" expr ")" block ("else" (block | if-statement))?
               | "while" "(" expr ")" block
               | "for" "(" NAME "in" expr ")" block
               | "break" ";" | "continue" ";"
               | "return" expr? ";"
               | "defer" expr ";"            # expr must be a call
               | "throw" expr ";"
               | "try" block "catch" "(" NAME ")" block
               | block
               | target "=" expr ";"         # target: NAME or expr "[" expr "]"
               | expr ";"
    block      = "{" statement* "}"

Expressions, loosest first, binary operators left-associative:
`||`, `&&`, `== !=`, `< <= > >=`, `+ -`, `* / %`, unary `- !`, then the
postfix forms call `f(a, b)` and index `a[i]`. Primaries are literals, names,
`(expr)`, list `[a, b]`, map `{k: v}` (`k` is any expression that must give a
string) and anonymous functions `fn(a, b) block`. A statement that begins with
`{` is a block; one that begins with `fn` followed by a name is a declaration.
Trailing commas are not allowed. Duplicate parameter names are a syntax error, as
are `break`/`continue` outside a loop of the current function and `return`
outside a function.

## Values and operators

Types: `int` (signed 64-bit, arithmetic wraps), `bool`, `nil`, `string`
(immutable), `list`, `map` (string keys, keeps insertion order), `function`.
Lists and maps are references. Only `false` and `nil` are falsy.

* `+`: two ints, two strings, or two lists (a new list).
* `- * / %` and unary `-`: ints only. `/` truncates toward zero and `%` takes
  the sign of the dividend.
* `< <= > >=`: two ints or two strings (by code point).
* `== !=`: values of different types are never equal. Strings, ints, bools,
  nil compare by value; lists and maps compare structurally (map order is
  ignored); functions by identity. Comparing cyclic structures is not tested.
* `&&` and `||` short-circuit and yield one of their operands. `!` yields a bool.
* Operands, call arguments and literal elements are evaluated left to right.
  In a call the callee is evaluated first, then the arguments, then the checks
  (is it a function, argument count). In `a[i] = v`, `a`, then `i`, then `v`.
  Both operands of a binary operator are evaluated before its type check.

Indexing: `list[i]` and `string[i]` need an int in `0..len-1` (no negative
indexes); strings index by code point. `map[k]` needs a string key that exists.
Assigning to a list index requires it to be in range; assigning to a map key
inserts or updates; strings cannot be assigned into.

## Scopes, functions, control

Every block, loop iteration, function call and catch clause makes a new scope.
The `for` variable and the `catch` name live in a scope just outside their block,
so the block may declare the same name again.
Names resolve through the lexically enclosing scopes at the moment of use, so a
function sees later declarations and later assignments of an enclosing scope.
`let` and `fn` declare in the current scope; declaring a name twice in one scope
is an error (parameters belong to the function body's scope). `let x = e;`
evaluates `e` before `x` exists. Assignment changes the nearest existing
binding. Builtins live in a scope around the program and may be shadowed or
reassigned.

`for` iterates a list's elements, a map's keys or a string's characters, taken as
a snapshot when the loop starts. Each iteration has its own copy of the loop
variable. A function without `return` value yields `nil`.

`defer f(x);` evaluates the callee and arguments immediately and calls the
function when the **enclosing function** returns or is left by an error (at top
level: when the program ends, normally or by an error). Deferred calls run last
in, first out. A `return` value is evaluated before they run. If a deferred call
raises, its error replaces the pending return or error, and the remaining
deferred calls still run. The "is a function" and argument-count checks happen
at the time of the `defer` statement.

`try` catches any error raised while running its block, including inside called
functions. The catch name is bound to the thrown value (for runtime errors, the
message string).

## Builtins

| Builtin | Behavior |
|---|---|
| `print(...)` | any number of values, `str` of each, joined by one space, then newline |
| `len(x)` | string, list or map |
| `str(x)` | see below |
| `int(s)` | string matching `-?[0-9]+` within the int range, else error |
| `push(list, v)` | append, yields nil |
| `pop(list)` | remove and yield the last element |
| `keys(map)` | new list of keys in order |
| `has(map, k)` | bool |
| `del(map, k)` | remove if present; yields whether it was present |
| `range(n)`, `range(a, b)` | list of ints from 0 or a up to but excluding the end |
| `type(x)` | `"int" "bool" "nil" "string" "list" "map" "function"` |

A wrong argument type is `type error`; a wrong number is the argument count error.

`str`: ints in decimal; `true`, `false`, `nil`; a string is itself; functions are
`<fn name>` (declared) or `<fn>` (anonymous; builtins are `<fn name>`); lists are
`[1, "a"]` and maps `{"k": 1}`. Strings inside a list or map (keys too) are
quoted using the four escapes. A list or map that contains itself, directly or
indirectly, prints that inner occurrence as `[...]` or `{...}`; the same
container appearing twice without a cycle prints in full both times.

## Errors

A syntax error anywhere prints `syntax error at line L` and exits 1 without
running anything. L is the line of the first token that cannot be parsed (for an
unterminated string or bad character, the line where it starts; at end of input,
the line of the last token).

Runtime errors, with exact messages:

| Message | When |
|---|---|
| `undefined variable: NAME` | reading or assigning an unbound name |
| `already declared: NAME` | duplicate declaration |
| `type error` | wrong operand, index, key, iteration or builtin argument type |
| `division by zero` | `/` or `%` by 0 |
| `index out of range` | list or string index |
| `missing key: K` | map read of absent key K |
| `not a function` | calling a non-function |
| `wrong argument count: expected N, got M` | N is the parameter count; for `range` with a bad count N is 2; for `print` there is none |
| `empty list` | `pop` of an empty list |
| `invalid integer: S` | `int(S)` failed |
| `stack overflow` | a call that would make more than 10000 Mica functions active at once |

An uncaught error or throw prints `uncaught error at line L: V` (V is `str` of the
value) and exits 1, after output already produced. L is where the value was
**first raised**: the line of the `throw` keyword; of the operator for operator
errors; of the `[` for index and key errors; of the `(` of the call for call,
builtin and stack overflow errors; of the name for name errors; of the `let` or
`fn` keyword for redeclaration (for a parameter clash, the clashing statement);
of the `for` keyword for a bad iterable; of the `{` for a non-string key in a
map literal. Passing through functions or deferred calls does not change L.
A `throw` inside a catch clause is a new raise.

## Limits and performance

Recursion 10000 calls deep must work. Each of these must run in under 10
seconds: naive recursive `fib(24)`; a `while` loop of 1,000,000 iterations doing
a little arithmetic.

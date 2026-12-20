# Writerly handle conventions 0.1

This document specifies the optional authoring layer implemented by
writerly-lsp 0.1. The [Gleam parser](https://github.com/vistuleB/writerly)
defines the underlying markup. A document can use other conventions.

## Names and declarations

Names are case-sensitive Unicode strings. Letters, combining marks and
numbers are allowed, along with `_ . : ' ^ -`. A final period, colon or
hyphen is punctuation outside the name. No normalization is applied.

- In a tag's initial attribute list, `handle=distance` declares a name.
  Whitespace after the equals sign is skipped. Whitespace, `#` and `|`
  terminate the name. The attribute key is case-sensitive.
- In prose or a code line, `distance##<<` declares a name at the beginning
  of a line, after a space or opening parenthesis, brace or bracket, or
  after an explicit `##` opener. For example, `prefix##distance##<<`.
- Decorators such as `distance#page1#page2##<<` are outside the name. Each
  contains one or more letters, marks, numbers or characters from `_ : ' -`.
- A same-line value extends through the next unescaped `>>##`. It may be
  followed immediately by another definition. Without that closer the
  declaration has no value. Example: `first##<<one>>##second##<<two>>##`.

## Uses

`>>distance` refers to a declaration in prose or an attribute. An odd
number of backslashes immediately before the operator escapes it. The
same escape rule applies to value closers. A trailing run of periods,
colons or hyphens is excluded from the name. Tags, fence metadata and
literal code lines do not introduce uses. A use in a `!!` comment can be
navigated and renamed but does not count toward usage diagnostics.

## Visibility and editing

Each highest directory containing a .wly file starts a tree within the
indexed workspace. Nested files belong to that tree. A path component
beginning with `#` restricts definitions to its subtree. A file beginning
with `#` has its own private scope. The deepest visible scope wins.
Multiple declarations there are ambiguous. A private declaration hides
a public declaration of the same name within the private scope.

Missing, inaccessible and ambiguous uses and duplicate definitions are
errors. A definition with no active uses receives a warning. Rename edits
only the name spans of the declaration and uses resolving to it, including
commented uses. It rejects conflicting names and stale offsets in closed
files. Editors apply the edits and choose their own save policy.

See `server_test.go` for examples, including UTF-16 positions and unsaved
changes. Asset paths, assembly order and rendering remain outside this server.

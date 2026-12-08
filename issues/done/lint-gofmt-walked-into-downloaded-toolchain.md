---
maintainer: AI
author: DawsonLin
workspace: .
ProjectFolder: .
ProjectRootFolder: .
ProjectCode: EVENT_HUB
programming_language: go
severity: medium
status: resolved
---

# `make lint` formatted a downloaded toolchain and rewrote 169 of its files

## Symptom

`make lint` exited with status 2 and reported 245 `gofmt` errors. Every error
came from `.tmp/go125`, a downloaded Go toolchain that predates this task. None
came from project sources.

## Root cause

The lint target ran `gofmt -w .` from the repository root. That walks every
directory it can reach, including directories that hold nothing the project
owns. `.tmp` is gitignored, so nothing in the build or test configuration
expects it to contain Go source, but a downloaded toolchain carries its own
`testdata` fixtures, which are valid Go files.

Two consequences followed:

- The lint step could never pass, because the fixtures are formatted for the
  toolchain's own conventions rather than this project's.
- `gofmt -w` **rewrites** files. An earlier lint run modified 169 files inside
  the toolchain, all of them `testdata` fixtures.

## Detection gap

The lint target was written when the repository root held only project code.
Nothing in the target expressed that assumption, and no check compared the set
of files `gofmt` touched against the set of files the project owns. A step that
silently widens its scope past the code it is meant to check looks identical to
a working step until it starts rewriting things it should never touch.

## Resolution

The format step now names the project directories instead of the repository
root:

```make
gofmt -w src cmd tests adaptors
```

`gofmt` accepts directories, so this formats the project's own code and nothing
else. The vet step already reached only project code, and each adaptor module is
vetted from its own directory because the root module does not contain them.

Verified: `make lint` exits 0, and no file under `.tmp/go125` was modified by
the run.

## The 169 rewritten files

The files an earlier run rewrote inside `.tmp/go125` were **left untouched and
are not committed**. The toolchain is not part of this repository, it predates
this task, and removing or reformatting it is an irreversible action on
something this task does not own. The toolchain still functions.

## Prevention rule

A formatting or linting step must name the directories it is responsible for.
Never point a recursive formatter at a repository root that can contain
downloaded dependencies, vendored trees, or toolchains: the step will rewrite
them, and because the rewrite succeeds the mistake is invisible until something
outside the project is found changed.
# Spec Delta

## ADDED Requirements

### Requirement: The OCR language can be set

An optional `ocr.language` string SHALL hold up to eight `+`-separated
tesseract names: each 1 to 32 ASCII letters, digits, underscores, dashes, or
slashes, starting with a letter or digit, at most 64 bytes total. Absent, null, `{}`, or `""` means `eng`.
`IDXR_OCR_LANGUAGE` and `--ocr-language` set it; an empty or whitespace-only
flag clears it, and `config set` without OCR input keeps it. Invalid shapes or
values are refused naming `ocr.language` with a single-line bounded error.

#### Scenario: Default language

- **WHEN** the file has no `ocr` section, a null section, an empty object, or
  an empty `language` value, and no OCR flag or variable is given
- **THEN** the configuration is valid and the effective OCR language is `eng`

#### Scenario: A valid language list

- **WHEN** the file sets `"ocr": {"language": "ind+eng"}` or
  `"ocr": {"language": "script/Latin+eng"}`
- **THEN** the configuration is valid and the effective OCR language has that
  value

#### Scenario: The setting is given by variable

- **WHEN** `IDXR_OCR_LANGUAGE=ind` is given without `--ocr-language`
- **THEN** the effective OCR language is `ind`

#### Scenario: The setting is given by flag

- **WHEN** `--ocr-language ind+eng` is given
- **THEN** the effective OCR language is `ind+eng` and the flag overrides a
  variable

#### Scenario: Empty or whitespace flag clears the setting

- **WHEN** `--ocr-language` is given as `""` or only whitespace
- **THEN** the `ocr` section is cleared and the effective language returns to
  `eng`

#### Scenario: Another setting is written

- **WHEN** `config set` changes an unrelated setting and gives no OCR flag or
  variable
- **THEN** the `ocr` section is kept unchanged

#### Scenario: A wrong JSON shape

- **WHEN** `ocr` is not an object, or `language` is not a string including
  `null`
- **THEN** the file is refused with a message naming `ocr.language`

#### Scenario: An invalid language value

- **WHEN** `language` has an empty `+` part, a leading, trailing, or doubled
  slash, an empty slash segment, a name not starting with a letter or digit,
  whitespace or a control character, an invalid character, a name longer than
  32 bytes, more than eight names, or exceeds 64 bytes
- **THEN** the value is refused naming `ocr.language` without putting a raw
  control character or an unbounded value in the error

### Requirement: The config command shows the OCR language

`idxr config` SHALL show the effective OCR language on an `ocr` row as
`language <value>`, marked `(default)` when the effective setting is absent or
empty. Its configuration JSON document SHALL carry the `ocr` object with its
`language` when the effective configuration has a non-null section and omit
`ocr` otherwise. The row SHALL keep an invalid overlaid value single-line and
bounded.

#### Scenario: A configured language

- **WHEN** the file sets `ocr.language` to `ind+eng` and no overlay changes it
- **THEN** the text form shows `language ind+eng` on the `ocr` row and the
  JSON document carries `"ocr": {"language": "ind+eng"}`

#### Scenario: The default language

- **WHEN** the effective configuration has no `ocr` section or an empty
  value
- **THEN** the text form shows `language eng (default)` on the `ocr` row

#### Scenario: A language from a flag or variable

- **WHEN** `--ocr-language ind` or `IDXR_OCR_LANGUAGE=ind` is given
- **THEN** the text form shows `language ind` on the `ocr` row without
  `(default)`, and the JSON document carries `"ocr": {"language": "ind"}`

#### Scenario: An empty section in JSON

- **WHEN** the effective configuration holds `{"ocr": {}}` or
  `{"ocr": {"language": ""}}`
- **THEN** the text form shows `language eng (default)` and the JSON document
  carries `"ocr": {"language": ""}`

#### Scenario: No OCR section in JSON

- **WHEN** the effective configuration has no non-null `ocr` section
- **THEN** the configuration JSON document holds no `ocr` key

#### Scenario: A long invalid value is bounded in output

- **WHEN** `--ocr-language` gives an invalid value longer than one line or
  with a control character
- **THEN** the error and the text-form `ocr` row are single-line and bounded,
  and neither contains the whole invalid value or a raw control character

### Requirement: An invalid OCR language fails like another invalid setting

A file whose `ocr.language` is invalid SHALL fail to load like any other
invalid configuration. `idxr config` SHALL exit 1 and name `ocr.language` in
the error; with `--json` the document SHALL set `error`, hold `config` null,
and hold an empty `problems` list. A flag or variable that gives an invalid
value SHALL be refused naming the setting and the flag or variable.

#### Scenario: An invalid file value is reported

- **WHEN** `idxr config` reads a file with an invalid `ocr.language`
- **THEN** it exits 1 naming `ocr.language`, and its JSON document has
  `error`, `config` null, and `problems` empty

#### Scenario: An invalid flag or variable is reported

- **WHEN** `idxr config --ocr-language 'eng+'` or
  `IDXR_OCR_LANGUAGE='eng+' idxr config` runs
- **THEN** the command fails naming `ocr.language` and the flag or variable
  that gave it, and writes no file

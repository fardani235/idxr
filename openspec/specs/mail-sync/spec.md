# mail-sync Specification

## Purpose

Brings a personal Gmail mailbox into a local folder of Markdown and PDF files,
incrementally and without changing the mailbox, so idxr can index and cite it.

## Requirements

### Requirement: The mailbox is found and read without changing it

The tool SHALL authenticate with the app password stored outside the
configuration file. It SHALL find the mailbox Gmail marks as All Mail by its
`\All` special-use attribute, and SHALL fall back to the name
`[Gmail]/All Mail` when the attribute is missing. It SHALL select that mailbox
read-only, and SHALL not read Spam or Trash. It SHALL NOT change the mailbox:
no message SHALL be marked read, moved, labelled, or deleted, and no message
text SHALL be sent to a model or another service.

#### Scenario: Nothing in the mailbox changes

- **WHEN** a sync has finished
- **THEN** the unread count and the labels of every message are as they were
  before it

#### Scenario: The mailbox name is localized

- **WHEN** the service names the mailbox in another language and marks it
  `\All`
- **THEN** the sync uses that mailbox

#### Scenario: The special-use attribute is missing

- **WHEN** the service has `[Gmail]/All Mail` but does not mark it `\All`
- **THEN** the sync uses `[Gmail]/All Mail`

#### Scenario: There is no All Mail

- **WHEN** the service offers neither an `\All` mailbox nor `[Gmail]/All Mail`
- **THEN** the run fails with a message that names All Mail

#### Scenario: Spam and Trash are skipped

- **WHEN** the account has a message in Spam and a message in Trash
- **THEN** neither message is written to the mail folder

### Requirement: The account is set up once

`idxr mail setup` SHALL verify the address and password by connecting. Only
after that succeeds SHALL it record the address and folder in the
configuration and store the password when it has one to store. The password
SHALL NOT be written to the configuration file. The address SHALL be one bare
address, and the folder SHALL be usable under the configuration rules.

#### Scenario: The password is stored outside the file

- **WHEN** setup succeeds and a keyring is available
- **THEN** the keyring holds the password and the configuration file holds the
  address and folder but not the password

#### Scenario: The password is wrong

- **WHEN** the server rejects the password
- **THEN** setup fails, nothing is written, and the message names the app
  password and the 2-Step Verification requirement

### Requirement: The password source

With no terminal, setup SHALL read the password from `IDXR_MAIL_PASSWORD`.
When a keyring is available, it SHALL store the password there. When none is,
it SHALL store nothing and use the environment on each run. With neither a
keyring nor the variable, setup SHALL refuse.

#### Scenario: No keyring, with the environment

- **WHEN** the machine has no keyring and `IDXR_MAIL_PASSWORD` is set
- **THEN** setup verifies with it, writes the address and folder, and stores no
  password

#### Scenario: No keyring, no environment

- **WHEN** the machine has no keyring and `IDXR_MAIL_PASSWORD` is not set
- **THEN** setup refuses and says where the password can come from

### Requirement: Each message becomes a Markdown file

Each message SHALL be written as one Markdown file in the mail folder, with
its subject, sender, recipients, date, and message identifier, followed by
the text body. A message with only an HTML body SHALL be converted to text.
Only the text parts and PDF attachments SHALL be fetched; any other
attachment SHALL be counted and skipped without being downloaded. A PDF
attachment SHALL be written beside the message as a PDF source.

#### Scenario: A plain-text message

- **WHEN** a message has a text body
- **THEN** its file holds the headers and the body, and the file is a source
  idxr can index

#### Scenario: HTML only

- **WHEN** a message has an HTML body and no text part
- **THEN** its file holds readable text converted from the HTML

#### Scenario: A PDF attachment

- **WHEN** a message carries a PDF attachment
- **THEN** the PDF is written beside the message and is indexed as a PDF
  source with page citations

#### Scenario: Another attachment

- **WHEN** a message carries an attachment that is not a PDF
- **THEN** the attachment is counted, not downloaded, and the message file is
  still written

#### Scenario: An oversized attachment

- **WHEN** a PDF attachment is larger than the size cap
- **THEN** it is counted and skipped, and the message file is still written

#### Scenario: A very long body

- **WHEN** a message's text body is longer than the body cap
- **THEN** the file holds the start of the body, a note that it was cut, and
  the headers

### Requirement: Quoted replies are trimmed

The body SHALL be trimmed of the trailing quoted reply: the quoted lines and
the attribution line above them. Text quoted above new text SHALL be kept.

#### Scenario: A reply with the previous message below it

- **WHEN** a message ends with `On … wrote:` and quoted lines
- **THEN** the written body stops before that attribution line

### Requirement: The sync is incremental

The tool SHALL record the mailbox's `UIDVALIDITY` and the UIDs it has written.
On each run it SHALL fetch the current UIDs that are not recorded, newest
first, and SHALL remove the files of a recorded UID that is no longer in the
mailbox. A changed `UIDVALIDITY` SHALL discard the recorded UIDs, the date
bound, and the generated files for that mailbox, and SHALL fetch the whole
mailbox again. A message that cannot be parsed SHALL be reported, recorded as
failed, and tried again on the next run.

#### Scenario: Only missing mail is fetched

- **WHEN** a sync runs after an earlier one
- **THEN** only the messages that were not written before are read

#### Scenario: A deleted message is removed

- **WHEN** a message is no longer in All Mail
- **THEN** its Markdown file and attachments are removed

#### Scenario: An interrupted sync resumes

- **WHEN** a sync is interrupted and started again
- **THEN** it fetches the messages it did not write and does not fetch the
  ones it already wrote

#### Scenario: The mailbox is reset

- **WHEN** `UIDVALIDITY` differs from the recorded value
- **THEN** the recorded UIDs, the date bound, and the generated files for that
  mailbox are discarded, and the whole mailbox is fetched again

#### Scenario: A failed message is tried again

- **WHEN** a message could not be parsed on one run
- **THEN** it is reported, and the next run fetches it again

### Requirement: A date bound and a later backfill

`--since DATE` SHALL limit the messages fetched to those the server received
on or after DATE, except new mail above the highest recorded UID, and SHALL
record the bound. DATE SHALL be `YYYY-MM-DD`. A later run SHALL keep the bound
until `--all` clears it or the mailbox is reset. `--all` SHALL fetch every
message that is not recorded, including older mail. The summary SHALL state
the bound.

#### Scenario: A date bound is used

- **WHEN** `--since` names a date
- **THEN** only messages the server received on or after that date are
  written, except new mail above the highest recorded UID, and the summary
  says so

#### Scenario: New mail before the bound

- **WHEN** a message above the highest recorded UID has a server date before
  the bound
- **THEN** it is fetched anyway

#### Scenario: The bound is lifted later

- **WHEN** a run after a `--since` run names `--all`
- **THEN** the older messages that were not written are fetched as well

### Requirement: A large sync asks first

A sync that would fetch more than 20,000 messages SHALL ask for confirmation
before fetching, unless `--yes` is given. Without a terminal, `--yes` SHALL be
required, and its absence SHALL exit 2. A declined question SHALL fetch
nothing, say so, and exit 0.

#### Scenario: The first sync is large

- **WHEN** the sync would fetch more than 20,000 messages and `--yes` is not
  given
- **THEN** the run asks before fetching

#### Scenario: The question is declined

- **WHEN** the user declines the question
- **THEN** nothing is fetched, the summary says so, and the status is 0

#### Scenario: A large sync without a terminal

- **WHEN** the sync is large, there is no terminal, and `--yes` is not given
- **THEN** the run refuses, fetches nothing, and the status is 2

### Requirement: The generated folder can be rebuilt

Deleting the mail folder and running sync SHALL rebuild it from the mailbox.

#### Scenario: The folder is deleted

- **WHEN** the mail folder is removed and sync runs
- **THEN** the messages are written again, and the mailbox is not changed

### Requirement: Failures are reported and bounded

A message that cannot be parsed SHALL be reported and skipped, and the run
SHALL continue. An authentication, network, or disk failure SHALL stop the run
with a message that names the cause. The run SHALL report the messages
fetched, skipped, removed, and failed.

#### Scenario: One message cannot be parsed

- **WHEN** one message has a body the parser cannot read
- **THEN** it is reported, the other messages are written, and the run finishes

#### Scenario: The network fails

- **WHEN** the connection drops during a sync
- **THEN** the run stops with the reason, and the next run resumes

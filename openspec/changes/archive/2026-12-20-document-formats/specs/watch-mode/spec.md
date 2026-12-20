# Spec Delta

## MODIFIED Requirements

### Requirement: Watched entries and directories

The watcher SHALL cover visible `.md`, `.markdown`, `.pdf`, `.txt`, `.html`,
`.docx`, and `.epub` files in the resolved folder and its visible
subdirectories, and SHALL ignore hidden entries and symbolic links as the
indexer's walk does. It SHALL add watches for directories created later and
stop watching directories removed or renamed.

#### Scenario: File changes

- **WHEN** a visible supported file is created, changed, renamed, or removed
- **THEN** a watch-triggered run is scheduled

#### Scenario: Hidden entries and links

- **WHEN** only a hidden entry or a symbolic link changes
- **THEN** no watched-file change is scheduled and the link is not followed

#### Scenario: Directory created

- **WHEN** a visible directory and a file inside it are created
- **THEN** the directory is watched and a run is scheduled

#### Scenario: Directory removed or renamed

- **WHEN** a watched directory is removed or renamed
- **THEN** the old path is no longer watched and a run is scheduled

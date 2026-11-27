# Spec Delta

## Purpose

Provides the application window: navigation between the library sections, the settings dialog, the appearance, and the way progress and errors are shown to the user.

## ADDED Requirements

### Requirement: Main window
The system SHALL open one main window titled "Leaks Manager" at startup, showing the Songs section. On Linux, closing the window SHALL quit the app. On macOS, closing the window SHALL leave the app running, and activating the app again SHALL reopen the window on the same library.

#### Scenario: Launch
- **WHEN** the user starts the app
- **THEN** a window opens on the Songs section

#### Scenario: Reopen on macOS
- **WHEN** the user closes the window on macOS and clicks the Dock icon
- **THEN** a new window opens and library actions work in it

### Requirement: Navigation
The system SHALL provide a sidebar with a Library group (Songs, Albums, Artists, Producers) and an Application group (Settings). Selecting a library entry SHALL show that section and mark the entry as current. The sidebar SHALL be collapsible.

#### Scenario: Switch section
- **WHEN** the user selects Albums
- **THEN** the album cards are shown and Albums is marked as the current entry

#### Scenario: Collapse
- **WHEN** the user toggles the sidebar
- **THEN** the sidebar hides and the section fills the window

### Requirement: Settings
The system SHALL provide a settings dialog with three options: clear the track number on newly uploaded songs, automatically make songs with no album into singles, and import songs to Apple Music. Saving SHALL persist the options, confirm the save and close the dialog. A settings update SHALL change only the options it names.

#### Scenario: Save
- **WHEN** the user ticks "Automatically make songs with no album into singles" and saves
- **THEN** the option is on after a restart and a confirmation is shown

#### Scenario: Fresh library
- **WHEN** settings are saved on a library that has never stored settings
- **THEN** the save takes effect

#### Scenario: Partial update
- **WHEN** only one option is changed
- **THEN** the other two keep their stored values

### Requirement: Appearance
The system SHALL follow the operating system's light or dark appearance.

#### Scenario: Dark mode
- **WHEN** the operating system is set to a dark appearance
- **THEN** the app renders with a dark theme

### Requirement: Error notification
When an action the user started fails, the system SHALL show a notification that names the action and gives the failure message, and SHALL stay usable.

#### Scenario: Failed save
- **WHEN** saving a producer is rejected because of a duplicate alias
- **THEN** a notification shows the reason and the dialog stays open with the user's input

#### Scenario: Partial tag failure
- **WHEN** an edit saves but two files cannot be tagged
- **THEN** a notification reads "Could not write tags to 2 songs"

### Requirement: Long work does not block the window
Importing files, writing tags and syncing SHALL run without freezing the window. While a dialog's action is in progress its inputs and buttons SHALL be disabled.

#### Scenario: Large import
- **WHEN** the user imports fifty files
- **THEN** the window keeps repainting and responding while the import runs

#### Scenario: Submit in progress
- **WHEN** the user presses the submit button of an edit dialog
- **THEN** the dialog's fields and buttons are disabled until the action finishes

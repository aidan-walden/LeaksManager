//! Port of "releases the input when a file cannot be read" from
//! `electron/metadata.test.ts`. Kept alone in its own test binary so other threads
//! cannot open or close descriptors while it counts them.

#![cfg(target_os = "linux")]

use std::fs;

use leaks_core::metadata::{MetadataTags, write_metadata};

#[test]
fn releases_the_input_when_a_file_cannot_be_read() {
    let dir = tempfile::tempdir().unwrap();
    let path = dir.path().join("corrupt.mp3");
    fs::write(&path, "not audio").unwrap();
    let open_fds = || fs::read_dir("/proc/self/fd").unwrap().count();
    let before = open_fds();

    for _ in 0..5 {
        let tags = MetadataTags {
            title: Some("x".into()),
            ..Default::default()
        };
        assert!(write_metadata(&path, &tags).is_err());
    }

    assert!(open_fds() <= before);
}

//! Leaks Manager core: database, domain logic, audio metadata, Apple Music and
//! upload paths. No UI dependency.

pub mod apple_music;
pub mod db;
pub mod domain;
pub mod error;
pub mod files;
pub mod import;
pub mod library;
pub mod metadata;
pub mod paths;

pub use error::{Error, Result};

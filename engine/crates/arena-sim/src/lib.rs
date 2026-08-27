//! The Agent Trading Arena simulator: market data, indicators, the shared
//! discrete-event engine, and the backtest driver.

pub mod agent;
pub mod backtest;
pub mod builtin;
pub mod contract;
pub mod data;
pub mod duel;
pub mod engine;
pub mod fillmodel;
pub mod indicators;
pub mod report;
pub mod risk;
pub mod screen;
pub mod snapshot;

pub use engine::{EngineConfig, SimEngine};

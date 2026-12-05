package config

import "os"

// Load reads settings from environment variables. Without any, the app runs on
// localhost in fixture mode: no cloud account and no cost.
func Load() (Config, error) { return load(os.Getenv) }

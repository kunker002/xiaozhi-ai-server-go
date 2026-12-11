// Package kagglenb embeds the Kaggle speech notebook so the server can push it through the Kaggle API.
package kagglenb

import _ "embed"

// Notebook is xiaozhi-speech-kaggle.ipynb.
//
//go:embed xiaozhi-speech-kaggle.ipynb
var Notebook []byte

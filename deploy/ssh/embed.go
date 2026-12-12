// Package sshspeech embeds the files the console uploads to a GPU server over SSH.
package sshspeech

import _ "embed"

// Launcher installs and runs the speech service and opens the ngrok tunnel.
//
//go:embed xiaozhi_speech.py
var Launcher []byte

// Server is the OpenAI-compatible ASR / TTS server (the same one the Kaggle notebook writes).
//
//go:embed speech_server.py
var Server []byte

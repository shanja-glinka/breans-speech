// Code generated from contract/errors.json. DO NOT EDIT.
package domain

const (
	// AudioUnreadable identifies the audio_unreadable error.
	AudioUnreadable Code = "audio_unreadable"
	// DecoderMissing identifies the decoder_missing error.
	DecoderMissing Code = "decoder_missing"
	// PathNotAllowed identifies the path_not_allowed error.
	PathNotAllowed Code = "path_not_allowed"
	// FileNotFound identifies the file_not_found error.
	FileNotFound Code = "file_not_found"
	// LanguageUnsupported identifies the language_unsupported error.
	LanguageUnsupported Code = "language_unsupported"
	// ModelNotInstalled identifies the model_not_installed error.
	ModelNotInstalled Code = "model_not_installed"
	// ModelUnknown identifies the model_unknown error.
	ModelUnknown Code = "model_unknown"
	// PolicyDenied identifies the policy_denied error.
	PolicyDenied Code = "policy_denied"
	// SettingInvalid identifies the setting_invalid error.
	SettingInvalid Code = "setting_invalid"
	// PackCorrupt identifies the pack_corrupt error.
	PackCorrupt Code = "pack_corrupt"
	// DownloadFailed identifies the download_failed error.
	DownloadFailed Code = "download_failed"
	// DiskFull identifies the disk_full error.
	DiskFull Code = "disk_full"
	// QueueFull identifies the queue_full error.
	QueueFull Code = "queue_full"
	// MemoryLimit identifies the memory_limit error.
	MemoryLimit Code = "memory_limit"
	// EngineFailed identifies the engine_failed error.
	EngineFailed Code = "engine_failed"
	// JobNotFound identifies the job_not_found error.
	JobNotFound Code = "job_not_found"
	// Cancelled identifies the cancelled error.
	Cancelled Code = "cancelled"
	// ServiceUnavailable identifies the service_unavailable error.
	ServiceUnavailable Code = "service_unavailable"
	// RequestInvalid identifies the request_invalid error.
	RequestInvalid Code = "request_invalid"
	// HomeUnsafe identifies the home_unsafe error.
	HomeUnsafe Code = "home_unsafe"
	// VersionConflict identifies the version_conflict error.
	VersionConflict Code = "version_conflict"
	// ModelInvalid identifies the model_invalid error.
	ModelInvalid Code = "model_invalid"
)

var errorsByCode = map[Code]Error{
	AudioUnreadable:     {AudioUnreadable, "The file is not a recording this program can read.", "Check the file, or convert it to WAV: ffmpeg -i INPUT -ar 16000 -ac 1 out.wav", false},
	DecoderMissing:      {DecoderMissing, "This format needs ffmpeg, which was not found.", "Install ffmpeg, or convert the file to WAV first.", false},
	PathNotAllowed:      {PathNotAllowed, "The file is outside the folders this agent may read.", "Add the folder with --allow-dir when starting the MCP server.", false},
	FileNotFound:        {FileNotFound, "The file does not exist.", "Check the path. It must be absolute or relative to the working folder.", false},
	LanguageUnsupported: {LanguageUnsupported, "No allowed model supports this language.", "See the languages: breans-speech models list", false},
	ModelNotInstalled:   {ModelNotInstalled, "The model is not installed, and installation is off.", "Install it: breans-speech models install MODEL", false},
	ModelUnknown:        {ModelUnknown, "There is no model with this name.", "See the names: breans-speech models list", false},
	PolicyDenied:        {PolicyDenied, "This installation does not allow the requested model or setting.", "Use an allowed model, or ask the operator to change the policy.", false},
	SettingInvalid:      {SettingInvalid, "The setting is unknown, or its value is out of range.", "See the settings: breans-speech settings explain", false},
	PackCorrupt:         {PackCorrupt, "A downloaded file does not match its expected digest.", "Remove it and install again: breans-speech models remove MODEL", true},
	DownloadFailed:      {DownloadFailed, "The model could not be downloaded.", "Check the connection and free disk space, then try again.", true},
	DiskFull:            {DiskFull, "There is not enough disk space for the model.", "Free some space, then try again.", true},
	QueueFull:           {QueueFull, "Too many recordings are waiting.", "Try again in a minute.", true},
	MemoryLimit:         {MemoryLimit, "Recognition needed more memory than allowed.", "Try a smaller model, or raise memory_cap_mb.", true},
	EngineFailed:        {EngineFailed, "The speech engine stopped unexpectedly.", "Try again. If it repeats, run: breans-speech doctor", true},
	JobNotFound:         {JobNotFound, "The job does not exist or its result has expired.", "Start the transcription again.", false},
	Cancelled:           {Cancelled, "The transcription was cancelled.", "Start it again if you still need it.", false},
	ServiceUnavailable:  {ServiceUnavailable, "The local speech service is not running and could not be started.", "Run: breans-speech doctor", true},
	RequestInvalid:      {RequestInvalid, "The request is malformed.", "Compare it with docs/API.md.", false},
	HomeUnsafe:          {HomeUnsafe, "The folder of the speech service belongs to another user or is open to others.", "Make it private: chmod 700 FOLDER", false},
	VersionConflict:     {VersionConflict, "A newer, incompatible speech service is running.", "Update this program, or stop the service: breans-speech stop", false},
	ModelInvalid:        {ModelInvalid, "The model file is damaged or belongs to another version.", "Install it again: breans-speech models remove MODEL, then models install MODEL", false},
}

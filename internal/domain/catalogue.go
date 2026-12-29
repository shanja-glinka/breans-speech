package domain

// Catalogue pins all downloadable model and engine files.
type Catalogue struct {
	Models  []Model
	Engines []Engine
}

// Model describes capabilities shared by its variants.
type Model struct {
	ID, Kind, Title, Engine, License, Source string
	Capabilities                             []string
	Settings                                 map[string]SettingSpec
	SharedFiles                              []File `json:"shared_files"`
	Variants                                 []Variant
	Evidence                                 map[string]any
}

// SettingSpec describes a catalogue-defined engine setting.
type SettingSpec struct {
	Type, Help        string
	Min, Max, Default int
}

// Variant carries the actual language coverage and measured resource needs.
type Variant struct {
	ID, Quantization string
	Languages        []string
	MemoryMB         int `json:"memory_mb"`
	Default          bool
	Files            []File
	Evidence         map[string]float64
}

// File pins the transferred bytes before any decompression.
type File struct {
	Asset, Name, URL, SHA256, Encoding string
	Bytes                              int64
}

// Engine pins one worker build for a GOOS/GOARCH platform.
type Engine struct {
	Name, Platform, Revision, License, Source, Build string
	Protocol                                         int
	Formats                                          []string
	File                                             File
}

// Key uniquely identifies a model pack.
type Key struct {
	Model   string `json:"model"`
	Variant string `json:"variant"`
}

// Assets identifies the verified executable and the files it may open.
type Assets struct {
	Executable string
	Files      map[string]string
}

// Policy belongs to the operator. A nil allow list is unrestricted.
type Policy struct {
	Models, Engines          []string
	MemoryMB, MaxSeconds     int
	DiskBytes                int64
	Downloads, AllowOverride bool
}

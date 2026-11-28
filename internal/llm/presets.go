package llm

// Preset is a starting point for the provider wizard. It fills in the form; the person still confirms the host and
// types the key. Nothing here is a promise about a provider: Notes says what was verified and what was not.
type Preset struct {
	ID, Label, Kind, BaseURL, SecretName, KeyPrefix string
	RPM, MaxConcurrent                              int
	Profile                                         Profile
	Notes                                           string
}

// Presets lists the providers the console knows how to start. Base URLs were checked against the providers' own
// documentation on 2026-10-17 unless Notes says otherwise.
func Presets() []Preset {
	return []Preset{
		{ID: "agy", Label: "Antigravity CLI bridge (agy subscription quota)", Kind: "openai", BaseURL: "http://172.18.0.1:18889/v1", SecretName: "AGY_BRIDGE_TOKEN",
			KeyPrefix: "agy-", RPM: 30, MaxConcurrent: 2,
			Notes: "Local OpenAI-compatible bridge (deploy/agy-llm-bridge.py) backed by the documented agy CLI and your Antigravity subscription quota (default gemini-3.8-flash-medium, or any model from `agy models`). Requires allow_private on the provider and deploy/user-steps/05-agy-bridge.ps1 running on your workstation."},
		{ID: "nvidia-nim", Label: "NVIDIA NIM (build.nvidia.com)", Kind: "openai", BaseURL: "https://integrate.api.nvidia.com/v1", SecretName: "NVIDIA_API_KEY",
			KeyPrefix: "nvapi-", RPM: 30, MaxConcurrent: 2,
			Notes: "OpenAI-compatible. Community reports say the free tier is about 40 requests per minute for the whole account and not meant for production: UNVERIFIED (NVIDIA's documentation gives no figure), so the default limiter is 30 requests per minute and 2 at a time; both are editable. Models differ in structured-output and tool support: run Qualify before pointing Hindsight at one."},
		{ID: "gemini", Label: "Google Gemini API (OpenAI-compatible endpoint)", Kind: "openai", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/", SecretName: "GEMINI_API_KEY",
			RPM: 15, MaxConcurrent: 2, Profile: Profile{ReasoningEffortFloor: "low"},
			Notes: "OpenAI-compatible endpoint from ai.google.dev. reasoning_effort is passed through; the value minimal is raised to low (a report says gemini-3.8-flash rejects it; Google's page does not say so: UNVERIFIED, the clamp is harmless). Model ids come without the models/ prefix."},
		{ID: "openrouter", Label: "OpenRouter", Kind: "openai", BaseURL: "https://openrouter.ai/api/v1", SecretName: "OPENROUTER_API_KEY", RPM: 30, MaxConcurrent: 4,
			Notes: "OpenAI-compatible aggregator. The model list route (GET /models) was not on the documentation page checked: UNVERIFIED; adding models by hand always works."},
		{ID: "anthropic", Label: "Anthropic", Kind: "anthropic", BaseURL: "https://api.anthropic.com", SecretName: "ANTHROPIC_API_KEY", RPM: 50, MaxConcurrent: 4,
			Notes: "Messages API, anthropic-version 2023-06-01. Structured output uses output_config.format; tools and tool_choice are translated."},
		{ID: "openai-compatible", Label: "Other OpenAI-compatible endpoint (base URL, key, model ids)", Kind: "openai", BaseURL: "", SecretName: "", RPM: 30, MaxConcurrent: 2,
			Notes: "For any server that speaks /chat/completions: vLLM, LM Studio, Ollama's /v1, a vendor you reach with a key. Give the API root that precedes /chat/completions."},
		{ID: "anthropic-compatible", Label: "Other Anthropic-compatible endpoint", Kind: "anthropic", BaseURL: "", SecretName: "", RPM: 30, MaxConcurrent: 2,
			Notes: "For gateways that speak /v1/messages."},
	}
}

// PresetByID returns one preset.
func PresetByID(id string) (Preset, bool) {
	for _, p := range Presets() {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

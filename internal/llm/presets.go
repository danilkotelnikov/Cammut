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
		{ID: "agy", Label: "Antigravity CLI bridge (agy subscription quota, 1M context)", Kind: "openai", BaseURL: "http://172.18.0.1:18889/v1", SecretName: "AGY_BRIDGE_TOKEN",
			KeyPrefix: "agy-", RPM: 30, MaxConcurrent: 2,
			Notes: "Local OpenAI-compatible bridge backed by the documented agy CLI and your Antigravity subscription quota (Gemini 4 Neon/Carbon/Argon/Hydrogen at 1,048,576 tokens and Claude Opus/Sonnet 5.5 at 1,000,000 tokens). Requires allow_private on the provider."},
		{ID: "colab-vllm", Label: "Colab Pro+ Worker Tunnel (Compute-3 vLLM / llama.cpp OpenAI server)", Kind: "openai", BaseURL: "http://127.0.0.1:18080/v1", SecretName: "COLAB_WORKER_KEY",
			RPM: 60, MaxConcurrent: 4, Profile: Profile{CompactToolOutput: true},
			Notes: "Stateless OpenAI-compatible GPU worker running on Cammut Colab Pro+ (Compute-3 G4/A100/H100) tunneled over loopback or private bridge. Enables automatic tool-output compaction to keep 64K-256K VRAM KV caches clean."},
		{ID: "redroom", Label: "RedRoom Local Door (127.0.0.1:7425 quota & DLP router)", Kind: "openai", BaseURL: "http://127.0.0.1:7425/v1", SecretName: "REDROOM_GATEWAY_TOKEN",
			RPM: 30, MaxConcurrent: 3, Profile: Profile{CompactToolOutput: true},
			Notes: "Local RedRoom+ OpenAI/Anthropic door on loopback port 7425 with quota awareness and hash/secret redaction. Enable allow_private when connecting from local Cammut."},
		{ID: "arc-gateway", Label: "Arc Local Gateway (127.0.0.1:7424 multi-route proxy)", Kind: "openai", BaseURL: "http://127.0.0.1:7424/merge/v1", SecretName: "ARC_GATEWAY_TOKEN",
			RPM: 60, MaxConcurrent: 4,
			Notes: "Arc Harness local gateway route (/merge/v1, /gc/v1, /timeweb/v1) on loopback port 7424. Enable allow_private when connecting from local Cammut."},
		{ID: "arcee", Label: "Arcee AI (Zero-Data-Retention OpenAI API)", Kind: "openai", BaseURL: "https://api.arcee.ai/api/v1", SecretName: "ARCEE_API_KEY",
			RPM: 60, MaxConcurrent: 4,
			Notes: "OpenAI-compatible Arcee AI inference endpoint (trinity-large 400B/13B sparse MoE) with zero data retention by default for Gate G3b verification."},
		{ID: "aq", Label: "AQ Loopback HTTP/2 Adapter (127.0.0.1:18766)", Kind: "openai", BaseURL: "http://127.0.0.1:18766/v1", SecretName: "AQ_API_KEY",
			RPM: 60, MaxConcurrent: 4,
			Notes: "Local curl_cffi HTTP/2 loopback bridge to api.aq.dev/v1 (hinoki-ho1 secondary behind Arcee-Trinity). Requires allow_private on the provider."},
		{ID: "refuseless", Label: "Refuseless AI (OpenAI-compatible endpoint)", Kind: "openai", BaseURL: "https://api.refuseless.com/v1", SecretName: "REFUSELESS_API_KEY",
			RPM: 60, MaxConcurrent: 4,
			Notes: "OpenAI-compatible endpoint supporting deepseek-v4.1-flash-fast and defensive triage models."},
		{ID: "nvidia-nim", Label: "NVIDIA NIM (build.nvidia.com)", Kind: "openai", BaseURL: "https://integrate.api.nvidia.com/v1", SecretName: "NVIDIA_API_KEY",
			KeyPrefix: "nvapi-", RPM: 30, MaxConcurrent: 2,
			Notes: "OpenAI-compatible. Community reports say the free tier is about 40 requests per minute for the whole account and not meant for production: UNVERIFIED (NVIDIA's documentation gives no figure), so the default limiter is 30 requests per minute and 2 at a time; both are editable. Models differ in structured-output and tool support: run Qualify before pointing Hindsight at one."},
		{ID: "gemini", Label: "Google Gemini API (OpenAI-compatible endpoint, 1M context)", Kind: "openai", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai/", SecretName: "GEMINI_API_KEY",
			RPM: 15, MaxConcurrent: 2, Profile: Profile{ReasoningEffortFloor: "low"},
			Notes: "OpenAI-compatible endpoint from ai.google.dev (Gemini 4 family supports 1,048,576 input tokens and 65,536 output tokens). reasoning_effort is passed through; minimal is raised to low. Model ids come without the models/ prefix."},
		{ID: "openrouter", Label: "OpenRouter", Kind: "openai", BaseURL: "https://openrouter.ai/api/v1", SecretName: "OPENROUTER_API_KEY", RPM: 30, MaxConcurrent: 4,
			Notes: "OpenAI-compatible aggregator. The model list route (GET /models) was not on the documentation page checked: UNVERIFIED; adding models by hand always works."},
		{ID: "anthropic", Label: "Anthropic (1M context)", Kind: "anthropic", BaseURL: "https://api.anthropic.com", SecretName: "ANTHROPIC_API_KEY", RPM: 50, MaxConcurrent: 4,
			Notes: "Messages API, anthropic-version 2023-06-01 (Claude 5.5 and 5.2 families support 1,000,000 input tokens and 128,000 output tokens). Structured output uses output_config.format; tools and tool_choice are translated."},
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

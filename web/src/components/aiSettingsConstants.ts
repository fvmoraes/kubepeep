// AI investigation settings constants (5E). Kept apart from the component so
// the card file only exports a component (fast refresh).

// AI_POLICY_VERSION binds the enablement acceptance to a policy revision; a
// change invalidates the corresponding acceptance (plan §6.1).
export const AI_POLICY_VERSION = '2026-01-beta'

export interface ProviderOption {
	id: string
	label: string
	local?: boolean
	// External providers stay unavailable until their contracts are homologated
	// (5F/5G). Ollama is local inference and needs no external term or key.
	homologated: boolean
}

export const AI_PROVIDERS: ProviderOption[] = [
	{ id: 'ollama', label: 'Ollama (local)', local: true, homologated: true },
	{ id: 'openai', label: 'OpenAI', homologated: false },
	{ id: 'groq', label: 'Groq', homologated: false },
	{ id: 'zai', label: 'Z.ai', homologated: false },
	{ id: 'google', label: 'Google', homologated: false },
	{ id: 'alibaba', label: 'Alibaba', homologated: false },
	{ id: 'ibm', label: 'IBM', homologated: false },
]

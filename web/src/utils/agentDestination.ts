import type { AgentConfigResponse, LLMProviderName, RedactionConfig } from '../api/types';

// Where a run sends the case's evidence, from the stored agent
// configuration, as the Start Agent dialog shows it. The server resolves the
// provider the same way before it accepts a start (checkRunProvider).

const providerLabels: Record<LLMProviderName, string> = {
  openai: 'OpenAI',
  anthropic: 'Anthropic',
  openrouter: 'OpenRouter',
  ollama: 'Ollama',
  openai_compatible: 'OpenAI-compatible server',
};

// The endpoint a provider's client uses when its base URL is empty; an
// OpenAI-compatible server has none.
const defaultBaseUrls: Record<LLMProviderName, string> = {
  openai: 'https://api.openai.com/v1',
  anthropic: 'https://api.anthropic.com',
  openrouter: 'https://openrouter.ai/api/v1',
  ollama: 'http://localhost:11434',
  openai_compatible: '',
};
const ollamaCloudBaseUrl = 'https://ollama.com/api';

const redactionLabels: Array<[keyof RedactionConfig, string]> = [
  ['strip_hostnames', 'hostnames'],
  ['strip_usernames', 'user names'],
  ['strip_paths', 'file paths'],
  ['strip_ips', 'IP addresses'],
];

// isLocalHost reports whether a URL's host name is on this machine or its
// private network: localhost, a loopback address (127.0.0.0/8, ::1), a
// private IPv4 address (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16), a
// unique local IPv6 address (fc00::/7), a link-local one (169.254.0.0/16,
// fe80::/10), or a name that only a local network or a container engine
// resolves (below .local, .home.arpa, .docker.internal or
// .containers.internal, or without a dot). Any other host counts as cloud.
export function isLocalHost(hostname: string): boolean {
  const host = hostname.replace(/^\[(.*)\]$/, '$1').replace(/\.$/, '').toLowerCase();
  if (/\.(local|home\.arpa|docker\.internal|containers\.internal)$/.test(host)) return true;
  if (/^[a-z][^.:]*$/.test(host)) return true;
  const ipv4 = host.match(/^(\d{1,3})\.(\d{1,3})\.\d{1,3}\.\d{1,3}$/);
  if (ipv4) {
    const [first, second] = [Number(ipv4[1]), Number(ipv4[2])];
    return first === 127 || first === 10
      || (first === 172 && second >= 16 && second <= 31)
      || (first === 192 && second === 168)
      || (first === 169 && second === 254);
  }
  return host === '::1' || /^f[cd][0-9a-f]{2}:/.test(host) || /^fe[89ab][0-9a-f]:/.test(host);
}

export type RunDestination =
  | { ready: false; reason: string }
  | {
    ready: true;
    provider: string;
    model: string;
    // The endpoint's host and port, e.g. "api.openai.com".
    host: string;
    local: boolean;
    redacted: string[];
    sentAsIs: string[];
  };

// runDestination says where a run started now would send evidence, or why
// it cannot start. loadFailure is why the configuration could not be read.
export function runDestination(config: AgentConfigResponse | null, loadFailure: string | null): RunDestination {
  const blocked = (reason: string): RunDestination => ({ ready: false, reason });
  if (loadFailure !== null) return blocked(`The agent configuration could not be loaded: ${loadFailure}`);
  if (config === null) return blocked('The agent configuration is loading.');
  if (config.load_error) {
    return blocked(`The stored agent configuration does not load: ${config.load_error}. Fix it in Configure LLM.`);
  }
  const configured: string = config.default_provider;
  if (!configured) return blocked('No model provider is set up. Choose one in Configure LLM.');
  if (!(configured in providerLabels)) {
    return blocked(`The provider ${configured} is not supported. Choose another in Configure LLM.`);
  }
  const name = configured as LLMProviderName;
  const settings = config.providers[name];
  const baseUrl = settings?.base_url?.trim() ?? '';
  const ollamaCloud = name === 'ollama'
    && (settings?.cloud === true || /^https:\/\/ollama\.com(\/api)?\/?$/i.test(baseUrl));
  const label = ollamaCloud ? 'Ollama Cloud' : providerLabels[name];
  if (!settings?.enabled) return blocked(`${label} is not enabled. Enable it in Configure LLM.`);
  if (((name !== 'ollama' && name !== 'openai_compatible') || ollamaCloud) && !settings.has_key) {
    return blocked(`${label} has no API key. Add one in Configure LLM.`);
  }
  if (name === 'openai_compatible' && !settings.model.trim()) {
    return blocked(`${label} has no model. Add one in Configure LLM.`);
  }
  let endpoint: URL;
  try {
    endpoint = new URL(baseUrl || (ollamaCloud ? ollamaCloudBaseUrl : defaultBaseUrls[name]));
  } catch {
    return blocked(`${label} has no usable endpoint. Check its base URL in Configure LLM.`);
  }
  const redaction = config.safety.redaction;
  return {
    ready: true,
    provider: label,
    model: settings.model,
    host: endpoint.host,
    local: !ollamaCloud && isLocalHost(endpoint.hostname),
    redacted: redactionLabels.filter(([key]) => redaction[key]).map(([, text]) => text),
    sentAsIs: redactionLabels.filter(([key]) => !redaction[key]).map(([, text]) => text),
  };
}

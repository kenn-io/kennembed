import { type App, type Model, identify } from "./choice";

export type Step = { title: string; code: string };

const server = "http://127.0.0.1:8421/v1";
const q = JSON.stringify;

// AgentsView cuts messages by characters, so short-context models need a cap.
const limits = ({ tokens }: Model) =>
  tokens > 2048
    ? ""
    : `max_input_chars = ${tokens > 512 ? 4000 : 1500}\nmodel_context_tokens = ${tokens}\n`;

// Granite 30M is the model every app runs through the built-in server. Other
// models need Kennembed on an address that survives a restart.
export function switchSteps(app: App, model: Model): Step[] {
  const builtIn = identify(model.name)?.title === "Granite 30M";
  const step = (title: string, code: string): Step => ({ title, code });
  if (app === "agentsview") {
    const steps = [
      step(
        "Replace the [vector.embeddings] tables in ~/.agentsview/config.toml",
        `[vector.embeddings]
model = ${q(model.name)}
dimension = ${model.dimensions}
query_prefix = ${q(model.queryPrefix)}
document_prefix = ${q(model.documentPrefix)}
${limits(model)}default_server = "kennembed"

[vector.embeddings.servers.kennembed]
${builtIn ? "local = true" : `endpoint = ${q(server)}\nbatch_size = 8\nconcurrency = 1\ntimeout = "5m"`}`,
      ),
      step(
        "Rebuild the index",
        "agentsview daemon restart\nagentsview index embeddings build",
      ),
    ];
    return builtIn ? steps : [fixedAddress, ...steps];
  }
  if (builtIn)
    return [
      step(
        "Switch and rebuild the index",
        {
          msgvault:
            "msgvault setup providers --local-embeddings\nmsgvault embeddings build --full-rebuild --yes",
          docbank: "docbank processing local --server local",
          kata: "kata daemon local-embeddings",
        }[app],
      ),
    ];
  if (app === "kata")
    return [
      fixedAddress,
      step(
        "Set the server in Kata's config.toml",
        `[search.embeddings]
local = false
base_url = ${q(server)}
model = ${q(model.name)}
dims = ${model.dimensions}
query_prefix = ${q(model.queryPrefix)}
document_prefix = ${q(model.documentPrefix)}
batch_size = 8
timeout_seconds = 300`,
      ),
      step("Rebuild the index", "kata daemon restart"),
    ];
  const flags = `--embedding-server ${server} \\
  --embedding-model ${model.name} \\
  --embedding-dimensions ${model.dimensions}`;
  return [
    fixedAddress,
    step(
      "Switch and rebuild the index",
      app === "msgvault"
        ? `msgvault setup providers ${flags}`
        : `docbank processing local ${flags}`,
    ),
  ];
}

const fixedAddress: Step = {
  title: "Keep Kennembed running on a fixed address",
  code: "kennembed serve --listen 127.0.0.1:8421",
};

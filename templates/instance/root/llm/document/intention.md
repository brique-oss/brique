# Intention — `/root/llm`

## Context responsibility

Create a `/root/llm` context whose responsibility is to make language-model inference accessible in Brique.

The context receives an already prepared inference request.

This request contains, in particular:

- the prompt to send to the model;
- inference parameters;
- the expected model characteristics or requirements.

From this request, `/root/llm` is responsible for resolving a suitable inference resource, executing the inference, and returning the response produced by the model.

The overall movement is:

```text
prompt
+ inference parameters
+ model requirements
↓
/root/llm
↓
resolution / routing
↓
model
↓
inference
↓
model response
```

## Inference request

The context does not construct the domain or reasoning prompt passed to it.

The prompt is an already prepared input of the inference request.

A request may also specify parameters such as:

- temperature or equivalent generation parameters;
- generation limit;
- expected response format when supported by the engine;
- reasoning level when the model or provider exposes this characteristic;
- other inference-specific parameters.

It may also express requirements for the desired model.

## Model characteristics

An inference request must be able to express the characteristics required for its execution without necessarily naming a concrete model directly.

These characteristics may include:

- model family or type;
- expected capability level;
- context-window size;
- reasoning capabilities;
- supported modalities;
- cost;
- latency;
- location;
- deployment constraints;
- local or remote availability;
- required hardware capabilities.

These characteristics are the input to the resolution mechanism.

## Resolution and routing

`/root/llm` must be able to resolve the requested characteristics to a concrete inference resource.

The movement can be represented as follows:

```text
inference requirements
↓
compatible model
↓
provider / engine
↓
endpoint / worker
↓
hardware resource
```

Resolution may take into account:

- model compatibility with the request;
- availability;
- load;
- cost;
- latency;
- deployment constraints;
- whether the model is local or remote;
- the state of execution resources.

## Load management and placement

Inference must be distributable across several available resources.

The context must allow a worker or execution resource to be selected according to factors including:

- current load;
- the loaded model;
- worker capabilities;
- GPU or other resource availability;
- constraints carried by the request.

Placement is part of the technical resolution of inference.

## Affinity and caching

Several related calls may benefit from affinity with the same execution resource when this allows an existing cache to be reused, particularly a context cache or an equivalent mechanism provided by the inference engine.

The resolution mechanism must be able to include this affinity among its placement criteria.

Affinity remains an execution property: it can optimize an inference but is not required for the inference to run.

## Model diversity

The context must support the use of multiple models.

The model may be selected according to the characteristics of the transformation to execute.

A simple request may be routed to a lightweight model.

A request requiring greater capability, context, or reasoning may be routed to a more powerful model.

Model selection is therefore an inference-resolution decision, not a fixed property of the caller.

## Instance model configuration

The `model_configuration` Matter in `/root/llm` starts as `{}`. Configure a provider connection and a default model before the first inference. The Launcher offers `fast` as the initial level. Every inference Wrapper applies the same saved configuration.

In Brique Launcher's Models view, select a provider and choose model identifiers from Models.dev or enter a custom provider and model. Enter the base URL if the catalog omits it, then save the URL with its protocol and authentication mode. Each Wrapper uses that saved connection for inference and token counting. A model selection without a connection returns `missing_connection` when used for inference. Refreshing the catalog updates the available choices. It leaves saved connections and model selections intact. A connection can use an API key managed by BriqueSec through the same view. The authorized secret is bound to the provider, protocol and exact base URL. A changed URL requires a key authorized for that URL. The stored key can be replaced or removed, and the affected wrapper must be restarted to change the value in use.

The Wrapper maps Brique messages, tools and generation options to the SDK's public interface. Rust uses GenAI. Python uses LiteLLM for Anthropic Messages and OpenAI Responses and its OpenAI client for OpenAI-compatible Chat Completions. Use native SDK options for sampling, token limits, stop sequences, reasoning effort and structured output wherever the SDK exposes them. The SDK adapts those options for the selected model. The Python 3.9 build uses an older LiteLLM release and keeps compatibility for Anthropic models whose sampling support that release cannot report.

The connection determines the transport, including the exact base URL and authentication. In particular, a Chat Completions connection keeps that protocol even when a model identifier is also recognized by a native provider. Models.dev helps choose and configure a model. The selected model, endpoint and SDK govern the request at runtime.

A model may use its default when it only supports default sampling. Preserve required features such as tools, the requested output format and the output token limit. A refusal by the SDK or provider remains an inference error. `tokens.count` uses the Messages counting endpoint on an Anthropic connection.

`/root/llm/infer` selects the model from its parameters.

| Selection | Resolution |
|---|---|
| Explicit provider and model | Use the requested pair through the existing direct call. |
| Level | Look up the level under the instance's default provider. |
| Provider and level | Look up the level under the requested provider. |
| No model selection | Use the instance's default provider and default level. |

If the requested mapping is missing, return a configuration error that identifies the provider and level.

### In-memory configuration (implementation constraint)

After connecting to the instance at process startup, the inference Wrapper reads and validates the configuration Matter once. It keeps the loaded configuration and its source revision in a read-only object for the lifetime of the process. Requests by level use this object directly. The Matter remains the persistent source.

The Launcher indicates that a saved change takes effect after a Wrapper restart. The next process loads the latest saved configuration. If loading fails, inference reports a configuration error for explicit and level-based requests.

## Result

`/root/llm` projects the SDK result into the common inference response. It returns the generated content, ordered tool calls, resolved model, usage and stop reason. Use the SDK's normalized fields wherever they preserve that contract. Keep native blocks needed for a later turn as opaque provider data, in order and with their signatures intact. The SDK receives those blocks when replaying the assistant turn to the same provider. Responses can continue from these blocks with provider-side storage disabled.

The transformation that requested the inference is responsible for understanding this response, transforming it, validating it against a domain contract, modifying Matters, or emitting new Intentions.

The LLM context stops at returning the inference result.

## Inference requests and responses are transient

`/root/llm` receives a request, calls the model, and returns the response. Both are **intermediate products** consumed by the next step.

- The **request** arrives as the `request` parameter. Below 64 KiB it travels by value; above that threshold, the wrapper runtime transports it as `@file` (the calling contexts and `/root/llm` belong to different wrappers) and deletes it after reading. Neither the caller nor the Capacity chooses this representation: it depends on the address.
- **Direct routing uses the separate `provider` parameter.** The router forwards the opaque request to the provider Capacity, which validates its content. The caller supplies the same provider in the routing parameter and in the request.
- The **response** returns in the same way, as a return value.
- The **transport representation is transparent to the Capacity**. Capacities declare an `object` parameter named `request`. A request passed by value remains valid for every caller.
- A Capacity that reads its request must resolve the parameter (`await params.value("request")`): reading the dictionary directly would return the unresolved transit reference.
- Anything that must be retained—for example, the model response as a fact in a Continuity—is retained by the transformation that requested inference, never by `/root/llm`. Keeping a record of exchanges is a testing or observation need carried by a dedicated provider (`infer.recorded` in `/root/atelier/validation_agentic/scenarios`), not by the inference path.

## Central intention

`/root/llm` carries Brique's generic LLM inference mechanism.

Its responsibility can be summarized as follows:

```text
receive
    a prompt
    inference parameters
    model requirements

resolve
    the model
    the engine / provider
    the execution resource

execute
    inference

return
    the model response
```

It therefore forms the boundary between an inference request expressed in Brique and the technical resources capable of executing it.

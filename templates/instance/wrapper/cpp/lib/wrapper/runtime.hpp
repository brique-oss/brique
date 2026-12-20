/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

#pragma once

#include <ctime>
#include <algorithm>
#include <cerrno>
#include <fcntl.h>
#include <atomic>
#include <chrono>
#include <csignal>
#include <atomic>
#include <condition_variable>
#include <cstdlib>
#include <filesystem>
#if !defined(_WIN32)
#include <unistd.h>
#else
#include <process.h>
#define getpid _getpid
#endif
#include <fstream>
#include <functional>
#include <memory>
#include <iostream>
#include <mutex>
#include <stdexcept>
#include <string>
#include <random>
#include <thread>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "constants.hpp"
#include "http.hpp"
#include "json.hpp"
#include "scheduler.hpp"
#include "settings.hpp"
#include "ws_client.hpp"

namespace wrapper {

inline std::string env_or(const char* key, const std::string& fallback = "") {
    const char* value = std::getenv(key);
    if (value == nullptr) {
        return fallback;
    }
    return std::string(value);
}

inline std::string now_rfc3339() {
    std::time_t now = std::time(nullptr);
    std::tm tm{};
#if defined(_WIN32)
    gmtime_s(&tm, &now);
#else
    gmtime_r(&now, &tm);
#endif
    char buffer[32];
    std::strftime(buffer, sizeof(buffer), "%Y-%m-%dT%H:%M:%SZ", &tm);
    return std::string(buffer);
}

inline std::string new_id() {
    static constexpr char kHex[] = "0123456789abcdef";
	std::string raw(32, '0');
    std::random_device rd;
	for (char& ch : raw) {
        ch = kHex[rd() & 0xF];
    }
	raw[12] = '4';
	raw[16] = kHex[8 + (rd() & 0x3)];
	return raw.substr(0, 8) + "-" + raw.substr(8, 4) + "-" + raw.substr(12, 4) + "-" + raw.substr(16, 4) + "-" + raw.substr(20, 12);
}

// The errors of a call, typed by what a caller reacts to. An engine response with status error carries an error: a code, a message and details
// whose reason says what happened. A call throws it as a CallError, and kind() says what a caller does about it. The reason decides first, the code
// when the reason says nothing known. The classification is shared by the three runtimes and fixed by vectors/errors.json.
class CallError : public std::runtime_error {
public:
    CallError(std::string code, const std::string& message, std::string details_raw)
        : std::runtime_error(message), code_(std::move(code)), details_(std::move(details_raw)) {}
    const std::string& code() const { return code_; }
    const std::string& details() const { return details_; }
    std::string reason() const { return json::string_field(details_, "reason"); }
    // busy: the callee refused the call BEFORE running it (asking again is safe; the library already did). revision_mismatch, line_count_mismatch:
    // read again. connection_lost: the call may have been executed, never ask again blindly. not_found. other.
    std::string kind() const {
        const std::string r = reason();
        if (r == "busy" || r == "loop busy") return "busy";
        if (r == "line_count_mismatch") return "line_count_mismatch";
        if (r == "revision_mismatch" || r == "revision not coherent") return "revision_mismatch";
        if (r == "connection_lost") return "connection_lost";
        return code_ == "not_found" ? "not_found" : "other";
    }
    // the call may have been executed: the reason connection_lost, or details.outcome "unknown" set by the engine (review X3-01)
    bool outcome_unknown() const { return kind() == "connection_lost" || json::string_field(details_, "outcome") == "unknown"; }
    bool busy() const { return kind() == "busy"; }
private:
    std::string code_;
    std::string details_;
};

// The CallError of the error object of an engine response (raw JSON); a missing field has its default.
// An awaited call that got no final response within its inactivity budget. It is never asked again, and what it posted for its
// callee is kept: the callee may still be running and about to take it (Wrapper.md §17.3).
class TimeoutError : public std::runtime_error {
public:
    explicit TimeoutError(const std::string& intention_id)
        : std::runtime_error("outbound intention inactivity timeout: " + intention_id) {}
};

inline CallError call_error_from(const std::string& error_raw) {
    const std::size_t first = error_raw.find_first_not_of(" \t\r\n");
    const bool object = first != std::string::npos && error_raw[first] == '{';
    const std::string code = object ? json::string_field(error_raw, "code") : "";
    const std::string message = object ? json::string_field(error_raw, "message") : "";
    return CallError(code.empty() ? "internal" : code, message.empty() ? "engine error" : message, object ? json::object_field(error_raw, "details", "{}") : "{}");
}

// A callee that is busy refuses BEFORE running the call: asking again is safe. A call that timed out is never asked again, it may have
// run. The rules are shared by the three runtimes and fixed by vectors/busy_retry.json.
inline bool is_busy_response(const std::string& response) {
    if (json::string_field(response, "status") != "error") return false;
    const std::string error = json::object_field(response, "error", "{}");
    const std::string reason = json::string_field(json::object_field(error, "details", "{}"), "reason");
    return reason == "busy" || reason == "loop busy";
}

inline int busy_attempts() { return static_cast<int>(setting_value("BRIQUE_BUSY_ATTEMPTS")); }

// The pause after the refusal of attempt number `attempt` (0 for the first); random is a number in [0, 1).
inline double busy_pause_ms(int attempt, double random) {
    const double base = static_cast<double>(setting_value("BRIQUE_BUSY_BASE_MS"));
    const double cap = static_cast<double>(setting_value("BRIQUE_BUSY_CAP_MS"));
    double doubled = base;
    for (int i = 0; i < attempt && i < 30; ++i) doubled *= 2;
    return (doubled < cap ? doubled : cap) * (0.5 + random);
}

// TransitError is a typed parameter failure. reason is one of: not_found,
// type_mismatch, wrong_wrapper, unreadable, invalid_reference, unsupported (the
// reasons of every runtime, vectors/failures.json). Its code is not_found when
// the reason is not_found, invalid otherwise.
class TransitError : public std::runtime_error {
public:
    TransitError(std::string reason, const std::string& message)
        : std::runtime_error(message), reason_(std::move(reason)) {}
    const std::string& reason() const { return reason_; }
    std::string code() const { return reason_ == "not_found" ? "not_found" : "invalid"; }

private:
    std::string reason_;
};

// MatterRef is durable semantic state: it is never read implicitly. Its JSON
// form is the wire form shared by every wrapper language, in intention.matters
// and in a returned payload: {"context","id"[,"mode"]}.
struct MatterRef {
    std::string context;
    std::string id;
    std::string mode;

    std::string json() const {
        std::string out = "{\"context\":" + json::quote(context) + ",\"id\":" + json::quote(id);
        if (!mode.empty()) out += ",\"mode\":" + json::quote(mode);
        return out + "}";
    }
};

namespace detail {

inline std::string trimmed(const std::string& value) {
    std::size_t begin = 0, end = value.size();
    while (begin < end && std::isspace(static_cast<unsigned char>(value[begin])) != 0) ++begin;
    while (end > begin && std::isspace(static_cast<unsigned char>(value[end - 1])) != 0) --end;
    return value.substr(begin, end - begin);
}

// matter_ref_from reads a MatterRef from a raw JSON object. It needs non-empty
// string context and id (surrounding whitespace ignored); mode is optional but,
// when present, must be a string or null. With exact=true any other field makes
// the object business data, not a reference.
inline bool matter_ref_from(const std::string& object_raw, bool exact, MatterRef& out) try {
    if (object_raw.empty() || object_raw.front() != '{') return false;
    if (exact) {
        for (const auto& entry : json::object_entries(object_raw)) {
            if (entry.first != "context" && entry.first != "id" && entry.first != "mode") return false;
        }
    }
    const std::string context_raw = json::raw_field(object_raw, "context", "");
    const std::string id_raw = json::raw_field(object_raw, "id", "");
    if (context_raw.empty() || context_raw.front() != '"' || id_raw.empty() || id_raw.front() != '"') return false;
    MatterRef ref;
    ref.context = trimmed(json::string_field(object_raw, "context"));
    ref.id = trimmed(json::string_field(object_raw, "id"));
    if (ref.context.empty() || ref.id.empty()) return false;
    if (json::has_key(object_raw, "mode")) {
        const std::string mode_raw = json::raw_field(object_raw, "mode", "null");
        if (mode_raw != "null") {
            if (mode_raw.empty() || mode_raw.front() != '"') return false;
            ref.mode = trimmed(json::string_field(object_raw, "mode"));
        }
    }
    out = ref;
    return true;
} catch (...) {
    return false;  // malformed JSON is never a reference
}

}  // namespace detail

class ParamsView {
public:
    using Resolver = std::function<std::string(const std::string&)>;
    using Releaser = std::function<void(const std::string&)>;

    // matters_raw is the intention.matters array. An entry without context or id
    // is ignored; it is delivered under its repr, or under its id when repr is
    // missing.
    explicit ParamsView(std::string raw, Resolver resolver = {}, Releaser releaser = {}, std::string matters_raw = "[]")
        : raw_(std::move(raw)), resolver_(std::move(resolver)), releaser_(std::move(releaser)),
          matters_raw_(std::move(matters_raw)) {}
    ParamsView(const ParamsView&) = delete;
    ParamsView& operator=(const ParamsView&) = delete;
    ~ParamsView() {
        if (!releaser_) return;
        try {
            for (const auto& item : json::object_entries(raw_)) {
                if (consumed_.count(item.first) == 0 && item.first != "@matter") releaser_(item.second);
            }
        } catch (...) {}
    }

    std::string value_raw(const std::string& key, const std::string& fallback = "null") const {
        if (resolved_.count(key) != 0) return resolved_.at(key);
        if (!json::has_key(raw_, key)) {
            // An incoming semantic Matter: its reference, never its content.
            const auto& incoming = incoming_matters();
            const auto found = incoming.find(key);
            if (found != incoming.end()) {
                std::string value = found->second.front().json();
                if (found->second.size() > 1) {         // several Matters under one name: the ordered list of their references
                    value = "[";
                    for (std::size_t i = 0; i < found->second.size(); ++i) value += (i == 0 ? "" : ",") + found->second[i].json();
                    value += "]";
                }
                resolved_[key] = value; consumed_.insert(key); return value;
            }
        }
        const std::string raw_value = json::raw_field(raw_, key, fallback);
        const std::string value = resolver_ ? resolver_(raw_value) : raw_value;
        resolved_[key] = value; consumed_.insert(key); return value;
    }

    // value is value_raw for a parameter the call must carry: an absent one is a TransitError "not_found", as in every runtime.
    std::string value(const std::string& key) const {
        if (resolved_.count(key) == 0 && !has(key)) throw TransitError("not_found", "missing parameter '" + key + "'");
        return value_raw(key);
    }

    std::string string_value(const std::string& key, const std::string& fallback = "") const {
        const std::string value = value_raw(key, "");
        if (value.empty() || value.front() != '"') return fallback;
        try { return json::parse_string_literal(value, 0); } catch (...) { return fallback; }
    }

    bool has(const std::string& key) const {
        return json::has_key(raw_, key) || incoming_matters().count(key) != 0;
    }

    // matter returns a parameter, or a field of a call result, as a MatterRef.
    // The Matter is never read. Two sources give the same typed answer: an
    // incoming semantic Matter (intention.matters), or a field holding exactly
    // the wire form {"context","id"[,"mode"]}, which is how a capacity returns a
    // Matter in its payload. Throws TransitError "not_found" when the name is
    // absent and "type_mismatch" when the field is not a Matter reference.
    MatterRef matter(const std::string& key) const {
        const auto& incoming = incoming_matters();
        const auto found = incoming.find(key);
        if (found != incoming.end()) {
            if (found->second.size() > 1) {
                throw TransitError("type_mismatch", "matter parameter '" + key + "' holds " + std::to_string(found->second.size()) +
                                                         " Matters: read it with matters()");
            }
            return found->second.front();
        }
        if (!json::has_key(raw_, key)) throw TransitError("not_found", "missing parameter '" + key + "'");
        MatterRef ref;
        if (!detail::matter_ref_from(json::raw_field(raw_, key, ""), true, ref)) {
            throw TransitError("type_mismatch",
                               "parameter '" + key + "' is not a Matter reference (expected context, id and optional mode)");
        }
        return ref;
    }

    // matters returns the ordered Matters bound under one name, never read. A name bound to one Matter gives a list of one.
    // Throws TransitError "not_found" when no Matter is bound under the name.
    std::vector<MatterRef> matters(const std::string& key) const {
        const auto& incoming = incoming_matters();
        const auto found = incoming.find(key);
        if (found == incoming.end()) throw TransitError("not_found", "missing matter parameter '" + key + "'");
        return found->second;
    }

    const std::string& raw() const {
        return raw_;
    }

private:
    const std::unordered_map<std::string, std::vector<MatterRef>>& incoming_matters() const {
        if (matters_parsed_) return matters_;
        matters_parsed_ = true;
        try {
            for (const std::string& item : json::array_items(matters_raw_)) {
                MatterRef ref;
                if (!detail::matter_ref_from(item, false, ref)) continue;
                std::string repr = detail::trimmed(json::string_field(item, "repr"));
                if (repr.empty()) repr = ref.id;
                matters_[repr].push_back(ref);          // several Matters under one name keep the order of the array
            }
        } catch (...) {
            matters_.clear();
        }
        return matters_;
    }

    std::string raw_;
    Resolver resolver_;
    Releaser releaser_;
    std::string matters_raw_;
    mutable bool matters_parsed_ = false;
    mutable std::unordered_map<std::string, std::vector<MatterRef>> matters_;
    mutable std::unordered_map<std::string, std::string> resolved_;
    mutable std::unordered_set<std::string> consumed_;
};

struct TransitTarget {
    std::string context;
    std::string cap;
    std::string type = kTypeUser;
};

// A capacity runs its calls in parallel, as many at once as the wrapper's concurrency allows.
// serial makes it run one call at a time, in arrival order; use it for a capacity that cannot
// run two calls at once and never waits on another call of itself.
struct CapacityBinding {
    std::string relative_context;
    std::string name;
    std::function<std::string(const ParamsView&)> callback;
    bool serial = false;
};

struct MatterBinding {
    std::string relative_context;
    std::string name;
    std::function<std::string()> read;
    std::function<void(const std::string&)> write;
    bool notify_on_write = false;
};

struct BindingsFragment {
    std::vector<CapacityBinding> capacities;
    std::vector<MatterBinding> matters;
    std::vector<std::function<void()>> shutdown;
};

struct OutboundParams {
    std::string to_context;
    std::string to_cap;
    std::string to_type = kTypeUser;
    std::string from_context;
    std::string from_cap;
    std::string from_type = kTypeExecution;
    std::string params_raw = "{}";
    std::string matters_raw = "[]";
    std::string root_intention_id;
    std::string parent_intention_id;
    int busy_attempts = 0;  // attempts in all for a call refused because its callee is busy; 0 for BRIQUE_BUSY_ATTEMPTS
};

struct ExecutionContext {
    std::string intention_id;
    std::string root_intention_id;
    std::string relative_context;
    std::string capacity;
    std::string delegation;
    // what the response to the intention being served is made of (a "running" response is one)
    std::string from_raw;          // the caller, as the intention gave it
    std::string to_context_raw;    // the context the intention was addressed to
    std::string to_type;
    // the transit references received in the results of the calls this capacity made, released when it ends unless resolved
    std::shared_ptr<std::vector<std::string>> held_results{};
    // set once the final answer of the capacity call has left (Wrapper.md §9.1): a "running" must not follow it
    std::shared_ptr<std::atomic<bool>> answered{};
};

// The key of a capacity in BRIQUE_CAPACITY_MAX_DURATION_MS: its name, prefixed by its rel_ctx and a "/" when it has one.
inline std::string capacity_duration_key(std::string relative_context, const std::string& name) {
    while (!relative_context.empty() && relative_context.front() == '/') relative_context.erase(relative_context.begin());
    while (!relative_context.empty() && relative_context.back() == '/') relative_context.pop_back();
    return relative_context.empty() ? name : relative_context + "/" + name;
}

// The longest run of one capacity (Wrapper.md §9.1): the bound its descriptor declares (brique.max_duration_s), passed by the engine in
// BRIQUE_CAPACITY_MAX_DURATION_MS (capacity key -> ms), or BRIQUE_MAX_DURATION_MS. An invalid entry is ignored, like a tolerant setting.
inline std::chrono::milliseconds capacity_max_duration(const std::string& durations, const std::string& relative_context, const std::string& name) {
    const long long declared = json::integer_field(durations, capacity_duration_key(relative_context, name), 0);
    return std::chrono::milliseconds(declared > 0 ? declared : setting_value("BRIQUE_MAX_DURATION_MS"));
}

inline thread_local ExecutionContext current_execution;

class ExecutionContextGuard {
public:
    explicit ExecutionContextGuard(ExecutionContext next) : previous_(current_execution) {
        current_execution = std::move(next);
    }
    ~ExecutionContextGuard() { current_execution = previous_; }
    ExecutionContextGuard(const ExecutionContextGuard&) = delete;
    ExecutionContextGuard& operator=(const ExecutionContextGuard&) = delete;

private:
    ExecutionContext previous_;
};

// A diagnostic on demand for a wrapper that stops answering. On the signal SIGUSR1 the state of the execution slots is written to
// $TMPDIR/brique_wrapper_tasks_<pid>.txt (kill -USR1 <pid of the wrapper>). The handler only sets a flag; a thread of the runtime writes the
// file, so that nothing unsafe runs in the handler. It only reads, and does nothing until the signal comes.
inline std::atomic<bool> state_dump_requested{false};
inline void on_state_dump_signal(int) { state_dump_requested.store(true); }

inline std::string dump_state(WorkScheduler& scheduler, std::string path = "") {
    if (path.empty()) path = (std::filesystem::temp_directory_path() / ("brique_wrapper_tasks_" + std::to_string(static_cast<long long>(getpid())) + ".txt")).string();
    const SchedulerStats stats = scheduler.stats();
    std::ofstream out(path);
    out << "pid " << getpid() << "\n"
        << "scheduler: slots free " << stats.free_slots << " of " << stats.max_concurrency << ", active " << stats.active << ", pending " << stats.pending
        << ", queued " << stats.queued << " of " << stats.queue_limit << ", refused " << stats.refused << ", locks " << stats.locks
        << ", ordered chains " << stats.ordered_chains << "\n"
        << "settings not at their default:";
    for (const auto& item : settings_not_default()) out << " " << item.first << "=" << item.second;
    out << (settings_not_default().empty() ? " none" : "") << "\n";
    return path;
}

// The message a capacity sends to say it is still working (vectors/running_response.json): it answers the intention being served, with no
// payload. The identity is the wrapper's, except in a delegated call where the engine stamps it.
inline std::string running_message(const std::string& wrapper_name, bool delegated, const std::string& intention_id, const std::string& from_raw,
                                   const std::string& cap, const std::string& type, const std::string& to_context_raw, const std::string& ts) {
    const std::string prefix = "@wrapper_" + wrapper_name + ":/";
    std::string context;
    if (to_context_raw.rfind(prefix, 0) == 0) {
        context = to_context_raw.substr(prefix.size());
        while (!context.empty() && context.front() == '/') context.erase(context.begin());
        while (!context.empty() && context.back() == '/') context.pop_back();
    }
    const std::string identity = delegated ? "{}" : "{\"id\":" + json::quote(wrapper_name) + ",\"kind\":\"wrapper\"}";
    return "{\"kind\":\"response\",\"ts\":" + json::quote(ts) + ",\"response\":{\"intention_id\":" + json::quote(intention_id) + ",\"to\":" + from_raw +
           ",\"from\":{\"context\":" + json::quote(context) + ",\"cap\":" + json::quote(cap) + ",\"type\":" + json::quote(type) + "},\"identity\":" + identity +
           ",\"status\":\"running\",\"payload\":{}}}";
}

class MatterClient;

class Runtime {
public:
    friend class MatterClient;   // the Matter client calls the engine through matter_call

    Runtime()
        : raw_ctx_dir_(env_or("BRIQUE_CTX_DIR")),
          ctx_dir_(raw_ctx_dir_.empty() ? std::filesystem::path{} : std::filesystem::absolute(raw_ctx_dir_)),
          ctx_id_(env_or("BRIQUE_CTX_ID")),
          wrapper_name_(env_or("BRIQUE_WRAPPER_NAME")),
          wrapper_src_dir_(std::filesystem::absolute(
              env_or("BRIQUE_WRAPPER_SRC_DIR", (ctx_dir_ / "code" / wrapper_name_).string()))),
          wrapper_build_dir_(std::filesystem::absolute(
              env_or("BRIQUE_WRAPPER_BUILD_DIR", (ctx_dir_ / "build" / wrapper_name_).string()))),
          wrapper_work_dir_(std::filesystem::absolute(
              env_or("BRIQUE_WORKDIR", (ctx_dir_ / "tmp" / ("wrapper_" + wrapper_name_)).string()))),
          transit_dir_(wrapper_work_dir_ / "transit"),
          transit_max_bytes_(static_cast<std::size_t>(strict_setting("BRIQUE_TRANSIT_MAX_BYTES"))),
          transit_ttl_seconds_(static_cast<std::size_t>(strict_setting("BRIQUE_TRANSIT_TTL_SECONDS"))),
          scheduler_(std::make_unique<WorkScheduler>(
              static_cast<std::size_t>(strict_setting("BRIQUE_MAX_CONCURRENCY")),
              static_cast<std::size_t>(strict_setting("BRIQUE_QUEUE_LIMIT")))) {
        allowed_context_root_ = ctx_dir_;
        capacity_durations_ = env_or("BRIQUE_CAPACITY_MAX_DURATION_MS");
        std::size_t components = 0; bool in_component = false;
        for (char ch : ctx_id_) { if (ch == '/') in_component = false; else if (!in_component) { ++components; in_component = true; } }
        for (std::size_t i = 1; i < components; ++i) allowed_context_root_ = allowed_context_root_.parent_path();
    }

    ~Runtime() { stop_expiry_worker(); }

    void load(const BindingsFragment& fragment) {
        if (raw_ctx_dir_.empty() || !std::filesystem::path(raw_ctx_dir_).is_absolute() ||
            ctx_dir_.empty() || !std::filesystem::is_directory(ctx_dir_) ||
            !std::filesystem::is_regular_file(ctx_dir_ / "context.json")) {
            throw std::runtime_error("missing BRIQUE_CTX_DIR");
        }
        if (ctx_id_.empty() || ctx_id_.front() != '/') {
            throw std::runtime_error("BRIQUE_CTX_ID must be a non-empty absolute context path");
        }
        if (wrapper_name_.empty()) {
            throw std::runtime_error("missing BRIQUE_WRAPPER_NAME");
        }
        register_bindings(fragment);
        transport_.connect(boundary_url());
        start_expiry_worker();
    }

    // register_bindings prepares the work directories and registers the bindings, without connecting to the engine.
    void register_bindings(const BindingsFragment& fragment) {
        std::filesystem::create_directories(wrapper_work_dir_);
        std::filesystem::create_directories(transit_dir_);
        // Every runtime exchanges canonical paths: the context directory can include a system alias (/var on macOS), and a
        // reference is refused when a symbolic link stands between the context tree and the file.
        transit_dir_ = std::filesystem::canonical(transit_dir_);
        sweep_transit_files();
        for (const auto& binding : fragment.capacities) {
            if (binding.name.empty() || !binding.callback) {
                throw std::runtime_error("invalid capacity binding");
            }
            const std::string key = make_key(binding.relative_context, binding.name);
            if (capacity_bindings_.count(key) != 0) {
                throw std::runtime_error("duplicate capacity binding: " + binding.name);
            }
            capacity_bindings_[key] = binding.callback;
            if (binding.serial) {
                serial_capacities_.insert(key);
            }
        }
        for (const auto& binding : fragment.matters) {
            if (binding.name.empty() || (!binding.read && !binding.write)) {
                throw std::runtime_error("invalid matter binding");
            }
            const std::string key = make_key(binding.relative_context, binding.name);
            if (matter_bindings_.count(key) != 0) {
                throw std::runtime_error("duplicate matter binding: " + binding.name);
            }
            matter_bindings_[key] = std::make_shared<MatterState>(binding);
        }
        for (const auto& hook : fragment.shutdown) {
            if (!hook) {
                throw std::runtime_error("invalid shutdown hook");
            }
        }
        shutdown_hooks_ = fragment.shutdown;
    }

    int run() {
#if !defined(_WIN32)
        // A write to a connection the engine closed must fail, not kill the process with SIGPIPE before its shutdown hooks (the Go, Rust and
        // Python runtimes ignore SIGPIPE too).
        std::signal(SIGPIPE, SIG_IGN);
#endif
        for (const auto& item : settings_not_default()) std::cerr << "cpp wrapper setting not at its default: " << item.first << "=" << item.second << "\n";
        std::atomic<bool> dumper_stop{false};
        std::thread dumper;
#if !defined(_WIN32)
        std::signal(SIGUSR1, on_state_dump_signal);
        dumper = std::thread([this, &dumper_stop] {
            while (!dumper_stop) {
                if (state_dump_requested.exchange(false)) {
                    try { std::cerr << "cpp wrapper state dumped to " << dump_state(*scheduler_) << "\n"; } catch (...) {}
                }
                std::this_thread::sleep_for(std::chrono::milliseconds(200));
            }
        });
#endif
        send_message(wrapper_ready_message());
        std::string raw;
        while (!stop_requested_ && transport_.receive_text(raw)) {
            route(raw);
        }
        // The connection is closed, by the engine or on request: no response can come any more. The calls that wait for one are freed BEFORE the
        // work in flight is waited for, since that work is stuck on those very waits.
        cancel_all("wrapper stopped");
        scheduler_->close();
        stop_expiry_worker();
        for (const auto& hook : shutdown_hooks_) {
            try { hook(); } catch (const std::exception& ex) {
                std::cerr << "cpp wrapper shutdown hook failed: " << ex.what() << "\n";
            }
        }
        transport_.close();
        dumper_stop = true;
        if (dumper.joinable()) dumper.join();
        return 0;
    }

    // The bounded execution of the wrapper: stats(), and the scheduler a CriticalSection takes its locks from.
    WorkScheduler& scheduler() { return *scheduler_; }

    const std::string& ctx_id() const { return ctx_id_; }
    const std::string& wrapper_name() const { return wrapper_name_; }

    // Say that the capacity being executed is still working: one "running" response for its call, which renews the inactivity budget of whoever
    // waits for it. It does nothing outside a capacity call. Use Keepalive to send it again and again.
    void notify_running() {
        if (current_execution.intention_id.empty()) return;
        if (current_execution.answered && current_execution.answered->load()) return;   // the call is over: nothing may follow its final answer
        send_message(running_message(wrapper_name_, !current_execution.delegation.empty(), current_execution.intention_id, current_execution.from_raw,
                                     current_execution.capacity, current_execution.to_type, current_execution.to_context_raw, now_rfc3339()),
                     current_execution.delegation);
    }

    void emit_intention(OutboundParams params) {
        send_message(outbound_message(params, false, new_id()));
    }

    // Send an intention and wait for its response. A callee that refuses it because it is busy is asked again (BRIQUE_BUSY_ATTEMPTS in all),
    // after a growing pause that does not hold an execution slot. A timeout is never retried.
    std::string emit_and_wait(OutboundParams params) {
        const int attempts = params.busy_attempts > 0 ? params.busy_attempts : busy_attempts();
        static thread_local std::mt19937_64 generator{std::random_device{}()};
        for (int attempt = 0;; ++attempt) {
            try {
                return emit_and_wait_once(params);
            } catch (const CallError& refused) {
                if (!refused.busy() || attempt >= attempts - 1) throw;
            }
            const double random = std::uniform_real_distribution<double>(0.0, 1.0)(generator);
            SlotYield pause_gives_its_slot_back;
            std::this_thread::sleep_for(std::chrono::duration<double, std::milli>(busy_pause_ms(attempt, random)));
        }
    }

    std::string emit_and_wait_once(OutboundParams params) {
        const std::string id = new_id();
        auto pending = std::make_shared<Pending>();
        {
            std::lock_guard<std::mutex> lock(pending_mu_);
            if (!closed_.empty()) throw call_error_from(json::raw_field(cancelled_response(id, closed_), "error", "null"));
            if (pending_.count(id) != 0) throw std::runtime_error("duplicate pending intention id");
            pending_[id] = pending;
        }
        try {
            send_message(outbound_message(params, true, id));
            SlotYield waiting_gives_its_slot_back;
            std::unique_lock<std::mutex> lock(pending->mu);
            std::size_t observed_activity = pending->activity;
            while (!pending->done) {
                // the silence budget (BRIQUE_CALL_SILENCE_MS): each "running" renews it
                const bool woke = pending->cv.wait_for(lock, std::chrono::milliseconds(setting_value("BRIQUE_CALL_SILENCE_MS")), [&] {
                    return pending->done || pending->activity != observed_activity;
                });
                if (!woke) throw TimeoutError(id);
                observed_activity = pending->activity;
            }
            if (json::string_field(pending->response, "status") != kStatusOk) {
                CallError failure = call_error_from(json::raw_field(pending->response, "error", "null"));
                if (json::string_field(json::object_field(pending->response, "error", "{}"), "message").empty()) {
                    failure = CallError(failure.code(), "outbound intention failed", failure.details());
                }
                throw failure;
            }
            const std::string payload = json::object_field(pending->response, "payload", "{}");
            {
                std::lock_guard<std::mutex> pending_lock(pending_mu_);
                pending_.erase(id);
            }
            return payload;
        } catch (...) {
            std::lock_guard<std::mutex> lock(pending_mu_);
            pending_.erase(id);
            throw;
        }
    }

    // Emit selects inline, @object, @file or transient @matter from target.
    //
    // A list is the one case where the runtime looks inside a value, one level deep: see emit_list.
    std::string emit(const std::string& value_raw, const TransitTarget& target) { return emit_value(value_raw, target, false); }

    // The hosted-code-facing halves of get and of the end of a call: resolve a raw parameter, release one nobody consumed.
    std::string resolve(const std::string& raw) {
        forget_held(raw);
        return resolve_transit(raw);
    }
    void release(const std::string& raw, bool received = true) { release_transit(raw, received); }

    // post_object posts a value for a capacity of this wrapper; post_file writes a JSON value as a transit file.
    std::string post_object(const std::string& value_raw) {
        const std::string id = "obj_" + new_id();
        std::lock_guard<std::mutex> lock(transit_mu_); transit_objects_[id] = value_raw;
        return "{\"@object\":" + json::quote(id) + ",\"wrapper\":" + json::quote(wrapper_name_) + ",\"type\":\"\"}";
    }
    std::string post_file(const std::string& value_raw) { return write_transit_file(value_raw, "json"); }
    std::size_t posted_objects() { std::lock_guard<std::mutex> lock(transit_mu_); return transit_objects_.size(); }
    std::size_t transit_files() const {
        std::size_t count = 0;
        for (const auto& entry : std::filesystem::directory_iterator(transit_dir_)) if (entry.is_regular_file()) ++count;
        return count;
    }

    // Test seams: replace the engine round trip and the HTTP data plane of the transient Matters.
    std::function<std::string(const std::string& context, const std::string& cap, const std::string& params)> matter_call_hook;
    std::function<std::string(const std::string& method, const std::string& url, const std::string& body)> http_hook;
    // Test seams: what the wrapper sends to the engine, and a message of the engine handed to the router.
    std::function<void(const std::string& frame)> send_hook;
    void deliver_for_test(const std::string& raw) { route(raw); }

    // Call prepares every JSON parameter using the destination address.
    std::string call(const TransitTarget& target, const std::unordered_map<std::string, std::string>& params) {
        return call(target, params, std::unordered_map<std::string, std::vector<MatterRef>>{});
    }

    // A MatterRef parameter travels in intention.matters with its name as repr,
    // never read; every other parameter is emitted from the destination address.
    std::string call(const TransitTarget& target, const std::unordered_map<std::string, std::string>& params,
                     const std::unordered_map<std::string, MatterRef>& matters) {
        std::unordered_map<std::string, std::vector<MatterRef>> lists;
        for (const auto& item : matters) lists[item.first] = {item.second};
        return call(target, params, lists);
    }

    // A list of MatterRef under one name travels as repeated entries of intention.matters with that name as repr, in the order
    // of the list.
    std::string call(const TransitTarget& target, const std::unordered_map<std::string, std::string>& params,
                     const std::unordered_map<std::string, std::vector<MatterRef>>& matters) {
        std::vector<std::string> posted;
        const auto release_posted = [&] { for (const std::string& ref : posted) release_transit(ref, false); };
        std::string raw = "{"; bool first = true;
        OutboundParams outbound;
        try {
            for (const auto& item : params) {
                const std::string out = emit(item.second, target);
                for (std::string& ref : posted_by(item.second, out)) posted.push_back(std::move(ref));
                if (!first) raw += ','; first = false; raw += json::quote(item.first) + ":" + out;
            }
            raw += "}";
            outbound.to_context=target.context; outbound.to_cap=target.cap; outbound.to_type=target.type; outbound.params_raw=raw;
            outbound.matters_raw = matters_array(matters);
        } catch (...) {
            release_posted();
            throw;
        }
        std::string payload;
        try {
            payload = emit_and_wait(outbound);
        } catch (const TimeoutError&) {
            throw;   // the callee may still be running and about to take what was posted
        } catch (...) {
            release_posted();   // not found, refused, failed: whatever the callee consumed is gone, the rest goes here
            throw;
        }
        hold_result(payload);
        return payload;
    }

    // posted_by lists the references the emission of value produced: out itself, or the elements of a list it walked. A
    // reference the caller gave is not the call's to release.
    static std::vector<std::string> posted_by(const std::string& value, const std::string& out) {
        if (is_transit_reference(value)) return {};
        if (is_transit_reference(out)) return {out};
        if (!is_json_array(out)) return {};
        const std::vector<std::string> given = is_json_array(value) ? json::array_items(value) : std::vector<std::string>{};
        const std::vector<std::string> items = json::array_items(out);
        std::vector<std::string> posted;
        for (std::size_t i = 0; i < items.size(); ++i) {
            if (is_transit_reference(items[i]) && (i >= given.size() || !is_transit_reference(given[i]))) posted.push_back(items[i]);
        }
        return posted;
    }

    // hold_result keeps the references of a call result (its fields, and the elements of a list field) so that the ones the
    // capacity does not resolve are released when it ends.
    void hold_result(const std::string& payload) {
        if (!current_execution.held_results) return;
        for (const auto& field : json::object_entries(payload)) {
            if (is_transit_reference(field.second)) current_execution.held_results->push_back(field.second);
            else if (is_json_array(field.second)) {
                for (const std::string& item : json::array_items(field.second)) {
                    if (is_transit_reference(item)) current_execution.held_results->push_back(item);
                }
            }
        }
    }

    static std::string reference_identity(const std::string& raw) {
        if (is_file_reference(raw)) return "@file:" + json::string_field(raw, "@file");
        if (is_object_reference(raw)) return "@object:" + json::string_field(raw, "@object");
        if (is_matter_reference(raw)) return "@matter:" + json::string_field(raw, "@matter");
        return "";
    }

    // forget_held drops from the held results what is about to be resolved (one reference, or the references of a list).
    void forget_held(const std::string& raw) {
        if (!current_execution.held_results) return;
        std::vector<std::string> resolved = is_json_array(raw) ? json::array_items(raw) : std::vector<std::string>{raw};
        auto& held = *current_execution.held_results;
        for (const std::string& item : resolved) {
            const std::string identity = reference_identity(item);
            if (identity.empty()) continue;
            held.erase(std::remove_if(held.begin(), held.end(), [&](const std::string& h) { return reference_identity(h) == identity; }), held.end());
        }
    }

    static std::string matters_array(const std::unordered_map<std::string, MatterRef>& matters) {
        std::unordered_map<std::string, std::vector<MatterRef>> lists;
        for (const auto& item : matters) lists[item.first] = {item.second};
        return matters_array(lists);
    }

    static std::string matters_array(const std::unordered_map<std::string, std::vector<MatterRef>>& matters) {
        std::string out = "["; bool first = true;
        for (const auto& item : matters) {
            for (const MatterRef& ref : item.second) {
                const std::string context = detail::trimmed(ref.context), id = detail::trimmed(ref.id), mode = detail::trimmed(ref.mode);
                if (context.empty() || id.empty()) throw TransitError("invalid_reference", "matter parameter '" + item.first + "' is incomplete");
                if (!first) out += ','; first = false;
                out += "{\"context\":" + json::quote(context) + ",\"id\":" + json::quote(id) + ",\"repr\":" + json::quote(item.first);
                if (!mode.empty()) out += ",\"mode\":" + json::quote(mode);
                out += "}";
            }
        }
        return out + "]";
    }

    // Decode the wrapper-only transport frame. Handle-free local control
    // messages remain raw for migration compatibility.
    static bool decode_wire_message(const std::string& raw, std::string& message, std::string& delegation) {
		try {
			auto exact_object = [](const std::string& value) {
				const std::size_t start = json::skip_ws(value, 0);
				if (start >= value.size() || value[start] != '{') return false;
				const std::size_t end = json::match_balanced(value, start, '{', '}');
				return json::skip_ws(value, end + 1) == value.size();
			};
			if (!exact_object(raw)) return false;
        delegation.clear();
        if (!json::has_key(raw, "brique_wrapper_frame")) {
            message = raw;
            return !json::string_field(raw, "kind").empty();
        }
        const auto entries = json::object_entries(raw);
        if (entries.size() != 3) return false;
        std::unordered_set<std::string> keys;
        for (const auto& entry : entries) keys.insert(entry.first);
        if (keys != std::unordered_set<std::string>{"brique_wrapper_frame", "message", "delegation"} ||
            json::string_field(raw, "brique_wrapper_frame") != "brique.wrapper/1") return false;
        delegation = json::string_field(raw, "delegation");
        if (delegation.size() != 43) return false;
        for (const char ch : delegation) {
            if (!(std::isalnum(static_cast<unsigned char>(ch)) != 0 || ch == '_' || ch == '-')) return false;
        }
        message = json::object_field(raw, "message", "");
		if (!exact_object(message)) return false;
        const std::string kind = json::string_field(message, "kind");
        return kind == kKindIntention || kind == kKindResponse;
		} catch (...) {
			message.clear();
			delegation.clear();
			return false;
		}
    }

private:
    using CapacityFn = std::function<std::string(const ParamsView&)>;
    struct MatterState {
        MatterBinding binding;
        std::mutex mu;

        explicit MatterState(MatterBinding value) : binding(std::move(value)) {}
    };
    struct Subscription {
        std::string id;
        std::string matter_id;
        std::string context;
        std::string target_context;
        std::string target_cap;
        std::string target_type;
        std::string owner_context;
        std::string owner_cap;
        std::string owner_type;
    };
    struct Pending {
        std::mutex mu;
        std::condition_variable cv;
        std::size_t activity = 0;
        bool done = false;
        std::string response;
    };

    std::string raw_ctx_dir_;
    std::filesystem::path ctx_dir_;
    // BRIQUE_CAPACITY_MAX_DURATION_MS as the engine passed it: capacity key -> ms (Wrapper.md §9.1)
    std::string capacity_durations_;
    std::string ctx_id_;
    std::string wrapper_name_;
    std::filesystem::path wrapper_src_dir_;
    std::filesystem::path wrapper_build_dir_;
    std::filesystem::path wrapper_work_dir_;
    std::filesystem::path transit_dir_;
    std::filesystem::path allowed_context_root_;
    std::size_t transit_max_bytes_;
    std::size_t transit_ttl_seconds_;
    WSClient transport_;
    std::atomic<bool> stop_requested_{false};
    std::unique_ptr<WorkScheduler> scheduler_;
    std::unordered_map<std::string, CapacityFn> capacity_bindings_;
    std::unordered_set<std::string> serial_capacities_;   // the others run their calls in parallel
    std::unordered_map<std::string, std::shared_ptr<MatterState>> matter_bindings_;
    std::vector<std::function<void()>> shutdown_hooks_;
    std::mutex subscriptions_mu_;
    std::unordered_map<std::string, Subscription> subscriptions_;
    std::mutex pending_mu_;
    std::string closed_;   // the reason of cancel_all, under pending_mu_
    std::unordered_map<std::string, std::shared_ptr<Pending>> pending_;
    std::mutex transit_mu_;
    std::unordered_map<std::string, std::string> transit_objects_;
    struct ExpiringMatter { std::chrono::steady_clock::time_point at; std::string owner; std::string id; long long revision; long long size; };
    std::mutex expiry_mu_;
    std::condition_variable expiry_cv_;
    bool expiry_stop_ = false;
    std::vector<ExpiringMatter> expiring_matters_;
    std::thread expiry_thread_;

    static std::string make_key(const std::string& relative_context, const std::string& name) {
        std::string rel = relative_context;
        while (!rel.empty() && rel.front() == '/') {
            rel.erase(rel.begin());
        }
        while (!rel.empty() && rel.back() == '/') {
            rel.pop_back();
        }
        return rel + "\n" + name;
    }

    std::string boundary_url() const {
        const std::string raw = read_file((ctx_dir_ / "context.json").string());
        const std::string interfaces = json::array_field(raw, "interfaces", "[]");
        for (const auto& item : split_top_level_objects(interfaces)) {
            if (json::string_field(item, "type") != "wrapper") {
                continue;
            }
            if (json::string_field(item, "name") != wrapper_name_) {
                continue;
            }
            if (json::string_field(item, "driver") != "ws") {
                continue;
            }
            const std::string cfg = json::object_field(item, "config", "{}");
            std::string path = json::string_field(cfg, "path", "/ws");
            std::string base_url = env_or("BRIQUE_WS_URL");
            while (!base_url.empty() && base_url.back() == '/') {
                base_url.pop_back();
            }
            if (!base_url.empty()) {
                return base_url + path;
            }
            std::string addr = json::string_field(cfg, "addr", env_or("BRIQUE_WS_ADDR"));
            if (addr.empty()) {
                throw std::runtime_error("shared websocket listener addr not provided");
            }
            std::string host = "127.0.0.1";
            std::string port;
            if (!addr.empty() && addr.front() == ':') {
                port = addr.substr(1);
            } else {
                const std::size_t colon = addr.rfind(':');
                if (colon != std::string::npos) {
                    host = addr.substr(0, colon);
                    port = addr.substr(colon + 1);
                    if (host.empty() || host == "0.0.0.0") {
                        host = "127.0.0.1";
                    }
                }
            }
            if (port.empty()) {
                throw std::runtime_error("shared websocket listener addr missing port");
            }
            return "ws://" + host + ":" + port + path;
        }
        throw std::runtime_error("wrapper websocket interface not found for " + wrapper_name_);
    }

    static std::string read_file(const std::string& path) {
        FILE* file = std::fopen(path.c_str(), "rb");
        if (file == nullptr) {
            throw std::runtime_error("failed to read " + path);
        }
        std::string out;
        char buffer[4096];
        while (true) {
            const std::size_t n = std::fread(buffer, 1, sizeof(buffer), file);
            if (n > 0) {
                out.append(buffer, n);
            }
            if (n < sizeof(buffer)) {
                if (std::feof(file) != 0) {
                    break;
                }
                std::fclose(file);
                throw std::runtime_error("failed reading " + path);
            }
        }
        std::fclose(file);
        return out;
    }

    static std::vector<std::string> split_top_level_objects(const std::string& array_raw) {
        std::vector<std::string> out;
        std::size_t i = json::skip_ws(array_raw, 0);
        if (i >= array_raw.size() || array_raw[i] != '[') {
            return out;
        }
        ++i;
        while (i < array_raw.size()) {
            i = json::skip_ws(array_raw, i);
            if (i >= array_raw.size() || array_raw[i] == ']') {
                break;
            }
            if (array_raw[i] != '{') {
                ++i;
                continue;
            }
            const std::size_t end = json::match_balanced(array_raw, i, '{', '}');
            out.push_back(array_raw.substr(i, end - i + 1));
            i = end + 1;
        }
        return out;
    }

    void route(const std::string& raw) {
		std::string message, delegation;
		if (!decode_wire_message(raw, message, delegation)) return;
		const std::string kind = json::string_field(message, "kind");
        if (kind == kKindResponse) {
			resolve_response(json::object_field(message, "response", "{}"));
            return;
        }
        if (kind != kKindIntention) {
            return;
        }
		const std::string intention = json::object_field(message, "intention", "{}");
        const std::string to = json::object_field(intention, "to", "{}");
        const std::string from = json::object_field(intention, "from", "{}");
        const std::string params_raw = json::object_field(intention, "params", "{}");
        const std::string matters_raw = json::array_field(intention, "matters", "[]");
        const std::string intention_id = json::string_field(intention, "intention_id");
        const std::string to_type = json::string_field(to, "type");
        const std::string to_cap = json::string_field(to, "cap");
		const std::string correlation_raw = json::object_field(intention, "correlation", "{}");

        if (to_type == kTypeExecution && to_cap == kCapWrapperStop) {
            stop_requested_ = true;
            return;
        }
        if (to_type == kTypeMatter) {
			schedule_matter(intention_id, from, to, params_raw, to_cap, correlation_raw, delegation);
            return;
        }
        if (to_type != kTypeUser) {
            // every intention is answered, as in every runtime: one this wrapper does not route says so
            ExecutionContext next = current_execution;
            next.delegation = delegation;
            const ExecutionContextGuard guard(std::move(next));
            send_message(error_response(intention_id, from, to_cap, to_type, json::string_field(to, "context"), "invalid",
                                        "unsupported wrapper intention", "{\"reason\":\"unsupported_type\"}"), delegation);
            return;
        }

        const std::string rel_ctx = target_context(json::string_field(to, "context"));
        const auto it = capacity_bindings_.find(make_key(rel_ctx, to_cap));
        if (it == capacity_bindings_.end()) {
			ExecutionContext next = current_execution;
			next.delegation = delegation;
			const ExecutionContextGuard guard(std::move(next));
			send_message(error_response(intention_id, from, to_cap, to_type, json::string_field(to, "context"),
                                                "not_found", "unknown wrapper capacity " + to_cap,
												"{\"reason\":\"unknown_cap\"}"), delegation);
            return;
        }

        const std::string work_key = "user:" + rel_ctx + ":" + to_cap;
        const std::string to_context = json::string_field(to, "context");
        const CapacityFn callback = it->second;
		const bool accepted = scheduler_->submit(work_key, [this, callback, params_raw, matters_raw, intention_id, from, to_cap, to_type, to_context, correlation_raw, delegation] {
            std::string root_id = json::string_field(correlation_raw, "root_intention_id");
            if (root_id.empty()) root_id = intention_id;
            auto answered = std::make_shared<std::atomic<bool>>(false);
			const ExecutionContextGuard guard(ExecutionContext{
                intention_id,
                root_id,
                target_context(to_context),
                to_cap,
				delegation,
				from,
				to_context,
				to_type,
				std::make_shared<std::vector<std::string>>(),
				answered,
			});
            // Past its maximum duration the caller is answered at once; the hosted code keeps its slot until it returns.
            struct Expiry {
                std::mutex mu;
                std::condition_variable cv;
                bool stop = false;
                std::thread thread;
                ~Expiry() {
                    { std::lock_guard<std::mutex> lock(mu); stop = true; }
                    cv.notify_all();
                    if (thread.joinable()) thread.join();
                }
            } expiry;
            const std::chrono::milliseconds limit = capacity_max_duration(capacity_durations_, current_execution.relative_context, to_cap);
            const ExecutionContext watched = current_execution;
            expiry.thread = std::thread([this, &expiry, limit, watched, intention_id, from, to_cap, to_type, to_context] {
                std::unique_lock<std::mutex> lock(expiry.mu);
                if (expiry.cv.wait_for(lock, limit, [&expiry] { return expiry.stop; })) return;
                lock.unlock();
                if (watched.answered->exchange(true)) return;
                const ExecutionContextGuard watcher(watched);
                send_message(error_response(intention_id, from, to_cap, to_type, to_context, "timeout",
                                            "capacity exceeded its maximum duration", "{\"reason\":\"max_duration_exceeded\"}"));
            });
            // the final answer leaves once only: after the timeout answer, the result is dropped and logged
            const auto answer = [this, &answered, &intention_id, &to_cap](const std::string& message) {
                if (answered->exchange(true)) {
                    std::cerr << "cpp wrapper event=late_result_dropped intention_id=" << intention_id << " cap=" << to_cap << "\n";
                    return;
                }
                send_message(message);
            };
            // the references received in the results of its calls and not resolved go when the capacity ends
            struct ReleaseHeld {
                Runtime* runtime;
                ~ReleaseHeld() {
                    if (!current_execution.held_results) return;
                    for (const std::string& ref : *current_execution.held_results) {
                        try { runtime->release_transit(ref, true); } catch (...) {}
                    }
                    current_execution.held_results->clear();
                }
            } release_held{this};
            try {
                const std::string payload = callback(ParamsView(
                    params_raw,
                    [this](const std::string& value) { return resolve_transit(value); },
                    [this](const std::string& value) { release_transit(value, true); },
                    matters_raw
                ));
				answer(ok_response(intention_id, from, to_cap, to_type, to_context, payload));
            } catch (const CallError& typed) {
                // a typed error (of a call the capacity made, or raised on purpose) travels up unchanged, as in every runtime
				answer(error_response(intention_id, from, to_cap, to_type, to_context, typed.code(), typed.what(),
                                            typed.details().empty() ? "{}" : typed.details()));
            } catch (const TransitError& transit) {
				answer(error_response(intention_id, from, to_cap, to_type, to_context, transit.code(),
                                            transit.what(), "{\"reason\":" + json::quote(transit.reason()) + "}"));
            } catch (const std::exception& ex) {
                const std::string error_id = new_id();
                std::cerr << "cpp wrapper capacity error id=" << error_id << ": " << ex.what() << "\n";
				answer(error_response(intention_id, from, to_cap, to_type, to_context,
                                                    "internal", "wrapper capacity failed",
												"{\"reason\":\"wrapper_capacity_failed\",\"error_id\":" + json::quote(error_id) + "}"));
            }
        }, serial_capacities_.count(make_key(rel_ctx, to_cap)) != 0);   // parallel unless declared serial
        if (!accepted) {
			ExecutionContext next = current_execution;
			next.delegation = delegation;
			const ExecutionContextGuard guard(std::move(next));
			send_message(error_response(intention_id, from, to_cap, to_type, to_context,
                                                "refused", "wrapper pending-work queue is full",
												"{\"reason\":\"busy\"}"));
        }
    }

 public:
    // Fails every pending wait with a "cancelled" error; a wait registered afterwards fails at once (as in the Python, Go and Rust runtimes).
    void cancel_all(const std::string& reason) {
        std::unordered_map<std::string, std::shared_ptr<Pending>> pending;
        {
            std::lock_guard<std::mutex> lock(pending_mu_);
            if (closed_.empty()) closed_ = reason;
            pending.swap(pending_);
        }
        for (auto& entry : pending) {
            {
                std::lock_guard<std::mutex> lock(entry.second->mu);
                entry.second->response = cancelled_response(entry.first, reason);
                entry.second->done = true;
            }
            entry.second->cv.notify_all();
        }
    }

    static std::string cancelled_response(const std::string& id, const std::string& reason) {
        return "{\"intention_id\":" + json::quote(id) + ",\"status\":\"error\",\"error\":{\"code\":\"cancelled\",\"message\":" +
               json::quote("wrapper shutdown: " + reason) + "}}";
    }

 private:

    void resolve_response(const std::string& response) {
        const std::string id = json::string_field(response, "intention_id");
        std::shared_ptr<Pending> pending;
        {
            std::lock_guard<std::mutex> lock(pending_mu_);
            const auto it = pending_.find(id);
            if (it == pending_.end()) {
                std::cerr << "cpp wrapper orphan response: " << id << "\n";
                return;
            }
            pending = it->second;
        }
        {
            std::lock_guard<std::mutex> lock(pending->mu);
            if (json::string_field(response, "status") == "running") {
                ++pending->activity;
            } else {
                pending->response = response;
                pending->done = true;
            }
        }
        pending->cv.notify_all();
    }

    std::string outbound_message(OutboundParams params, bool await_response, const std::string& id) const {
        if (params.from_context.empty()) params.from_context = current_execution.relative_context;
        if (params.from_cap.empty()) params.from_cap = current_execution.capacity;
		if (!current_execution.delegation.empty()) {
			params.root_intention_id = current_execution.root_intention_id.empty()
				? current_execution.intention_id : current_execution.root_intention_id;
			params.parent_intention_id = current_execution.intention_id;
		}
        if (params.root_intention_id.empty()) {
            params.root_intention_id = current_execution.root_intention_id.empty()
                ? current_execution.intention_id : current_execution.root_intention_id;
        }
        if (params.parent_intention_id.empty()) params.parent_intention_id = current_execution.intention_id;
		const std::string identity = current_execution.delegation.empty()
			? "{\"id\":" + json::quote(wrapper_name_) + ",\"kind\":\"wrapper\"}"
			: "{}";
		return "{\"kind\":\"intention\",\"ts\":" + json::quote(now_rfc3339()) +
            ",\"intention\":{\"intention_id\":" + json::quote(id) +
            ",\"await_response\":" + (await_response ? "true" : "false") +
            ",\"to\":{\"context\":" + json::quote(params.to_context) + ",\"cap\":" + json::quote(params.to_cap) +
            ",\"type\":" + json::quote(params.to_type) + "}," +
            "\"from\":{\"context\":" + json::quote(params.from_context) + ",\"cap\":" + json::quote(params.from_cap) +
            ",\"type\":" + json::quote(params.from_type) + "}," +
			"\"identity\":" + identity + "," +
            "\"params\":" + params.params_raw + ",\"matters\":" + params.matters_raw + "," +
            "\"correlation\":{\"root_intention_id\":" + json::quote(params.root_intention_id) +
            ",\"parent_intention_id\":" + json::quote(params.parent_intention_id) + "}}}";
    }

    void schedule_matter(
        const std::string& intention_id,
        const std::string& from,
        const std::string& to,
        const std::string& params_raw,
		const std::string& cap,
		const std::string& correlation_raw,
		const std::string& delegation
    ) {
        const std::string context_raw = json::string_field(to, "context");
        const std::string rel_ctx = target_context(context_raw);
        const std::string matter_id = json::string_field(params_raw, "matter_id");
        const std::string sub_id = json::string_field(params_raw, "sub_id");
        const std::string key = (cap == kCapMatterSubscribe || cap == kCapMatterUnsubscribe)
            ? "matter:subscription:" + sub_id
            : "matter:" + rel_ctx + ":" + matter_id;
        const bool accepted = scheduler_->submit(
            key,
			[this, intention_id, from, context_raw, rel_ctx, params_raw, cap, matter_id, sub_id, correlation_raw, delegation] {
			std::string root_id = json::string_field(correlation_raw, "root_intention_id");
			if (root_id.empty()) root_id = intention_id;
			const ExecutionContextGuard guard(ExecutionContext{intention_id, root_id, rel_ctx, cap, delegation, from, context_raw, kTypeMatter});
            try {
                handle_matter(intention_id, from, context_raw, rel_ctx, params_raw, cap, matter_id, sub_id);
            } catch (const CallError& typed) {
				send_message(error_response(intention_id, from, cap, kTypeMatter, context_raw, typed.code(), typed.what(),
                                            typed.details().empty() ? "{}" : typed.details()));
            } catch (const std::exception& ex) {
                const std::string error_id = new_id();
                std::cerr << "cpp wrapper matter error id=" << error_id << ": " << ex.what() << "\n";
				send_message(error_response(intention_id, from, cap, kTypeMatter, context_raw,
                                                    "internal", "wrapper matter operation failed",
                                                    "{\"reason\":\"wrapper_matter_failed\",\"error_id\":" + json::quote(error_id) + "}"));
            }
            }
        );
        if (!accepted) {
			ExecutionContext next = current_execution;
			next.delegation = delegation;
			const ExecutionContextGuard guard(std::move(next));
			send_message(error_response(intention_id, from, cap, kTypeMatter, context_raw,
                                                "refused", "wrapper pending-work queue is full",
                                                "{\"reason\":\"busy\"}"));
        }
    }

    void handle_matter(
        const std::string& intention_id,
        const std::string& from,
        const std::string& context_raw,
        const std::string& rel_ctx,
        const std::string& params_raw,
        const std::string& cap,
        const std::string& matter_id,
        const std::string& sub_id
    ) {
        if (cap == kCapMatterSubscribe) {
            subscribe(intention_id, from, context_raw, rel_ctx, params_raw, matter_id, sub_id);
            return;
        }
        if (cap == kCapMatterUnsubscribe) {
            unsubscribe(intention_id, from, context_raw, matter_id, sub_id);
            return;
        }
        const auto it = matter_bindings_.find(make_key(rel_ctx, matter_id));
        if (it == matter_bindings_.end()) {
			send_message(error_response(intention_id, from, cap, kTypeMatter, context_raw,
                                                "not_found", "unknown wrapper matter " + matter_id,
                                                "{\"reason\":\"unknown_matter\"}"));
            return;
        }
        const auto state = it->second;
        if (cap == kCapMatterRead) {
            if (!state->binding.read) {
                throw std::runtime_error("matter is not readable");
            }
            std::string value;
            {
                std::lock_guard<std::mutex> lock(state->mu);
                value = state->binding.read();
            }
            const std::string payload = "{\"kind\":\"inline\",\"bytes\":" +
                json::quote(base64_encode(value)) + ",\"size\":" + std::to_string(value.size()) + "}";
			send_message(ok_response(intention_id, from, cap, kTypeMatter, context_raw, payload));
            return;
        }
        if (cap == kCapMatterWrite) {
            if (!state->binding.write) {
                throw std::runtime_error("matter is not writable");
            }
            std::string value = json::raw_field(params_raw, "value", "");
            if (value.empty()) value = json::raw_field(params_raw, "data", "");
            if (value.empty()) throw std::runtime_error("no writable value found in params");
            {
                std::lock_guard<std::mutex> lock(state->mu);
                state->binding.write(value);
            }
            const std::size_t notified = state->binding.notify_on_write
                ? notify_subscribers(rel_ctx, matter_id, value)
                : 0;
            const std::string payload = "{\"ok\":true,\"matter_id\":" + json::quote(matter_id) +
                ",\"substance_mode\":\"wrapper\",\"notified\":" + std::to_string(notified) + "}";
			send_message(ok_response(intention_id, from, cap, kTypeMatter, context_raw, payload));
            return;
        }
		send_message(error_response(intention_id, from, cap, kTypeMatter, context_raw,
                                            "invalid", "unsupported wrapper matter operation",
                                            "{\"reason\":\"unsupported_matter_cap\"}"));
    }

    void subscribe(
        const std::string& intention_id, const std::string& from, const std::string& context_raw,
        const std::string& rel_ctx, const std::string& params_raw,
        const std::string& matter_id, std::string sub_id
    ) {
        if (sub_id.empty()) sub_id = new_id();
        const std::string target_raw = json::object_field(params_raw, "target", from);
        Subscription sub{
            sub_id, matter_id, rel_ctx,
            json::string_field(target_raw, "context"), json::string_field(target_raw, "cap"), json::string_field(target_raw, "type"),
            json::string_field(from, "context"), json::string_field(from, "cap"), json::string_field(from, "type")
        };
        if (matter_id.empty() || sub.target_context.empty() || sub.target_cap.empty() || sub.target_type.empty()) {
			send_message(error_response(intention_id, from, kCapMatterSubscribe, kTypeMatter, context_raw,
                                                "invalid", "matter_id and a complete notification target are required",
                                                "{\"reason\":\"invalid_subscription\"}"));
            return;
        }
        {
            std::lock_guard<std::mutex> lock(subscriptions_mu_);
            const auto existing = subscriptions_.find(sub_id);
            if (existing != subscriptions_.end()) {
                const Subscription& old = existing->second;
                if (old.matter_id != sub.matter_id || old.context != sub.context ||
                    old.owner_context != sub.owner_context || old.owner_cap != sub.owner_cap || old.owner_type != sub.owner_type ||
                    old.target_context != sub.target_context || old.target_cap != sub.target_cap || old.target_type != sub.target_type) {
					send_message(error_response(intention_id, from, kCapMatterSubscribe, kTypeMatter, context_raw,
                                                        "refused", "subscription identifier is already in use",
                                                        "{\"reason\":\"duplicate_sub_id\"}"));
                    return;
                }
            } else {
                subscriptions_[sub_id] = sub;
            }
        }
        const std::string payload = "{\"ok\":true,\"matter_id\":" + json::quote(matter_id) +
            ",\"sub_id\":" + json::quote(sub_id) + ",\"substance_mode\":\"wrapper\"}";
		send_message(ok_response(intention_id, from, kCapMatterSubscribe, kTypeMatter, context_raw, payload));
    }

    void unsubscribe(
        const std::string& intention_id, const std::string& from, const std::string& context_raw,
        const std::string& matter_id, const std::string& sub_id
    ) {
        if (matter_id.empty() || sub_id.empty()) {
			send_message(error_response(intention_id, from, kCapMatterUnsubscribe, kTypeMatter, context_raw,
                                                "invalid", "matter_id and sub_id are required",
                                                "{\"reason\":\"invalid_subscription\"}"));
            return;
        }
        bool removed = false;
        {
            std::lock_guard<std::mutex> lock(subscriptions_mu_);
            const auto it = subscriptions_.find(sub_id);
            if (it != subscriptions_.end()) {
                const Subscription& sub = it->second;
                if (sub.owner_context != json::string_field(from, "context") ||
                    sub.owner_cap != json::string_field(from, "cap") || sub.owner_type != json::string_field(from, "type")) {
					send_message(error_response(intention_id, from, kCapMatterUnsubscribe, kTypeMatter, context_raw,
                                                        "refused", "subscription belongs to another caller",
                                                        "{\"reason\":\"subscription_owner_mismatch\"}"));
                    return;
                }
                subscriptions_.erase(it);
                removed = true;
            }
        }
        const std::string payload = "{\"ok\":true,\"matter_id\":" + json::quote(matter_id) +
            ",\"sub_id\":" + json::quote(sub_id) + ",\"removed\":" + (removed ? "true" : "false") +
            ",\"substance_mode\":\"wrapper\"}";
		send_message(ok_response(intention_id, from, kCapMatterUnsubscribe, kTypeMatter, context_raw, payload));
    }

    std::size_t notify_subscribers(const std::string& rel_ctx, const std::string& matter_id, const std::string& value_raw) {
        std::vector<Subscription> snapshot;
        {
            std::lock_guard<std::mutex> lock(subscriptions_mu_);
            for (const auto& item : subscriptions_) snapshot.push_back(item.second);
        }
        std::size_t notified = 0;
        for (const auto& sub : snapshot) {
            if (sub.matter_id != matter_id || trim_slashes(sub.context) != trim_slashes(rel_ctx)) continue;
			const bool delegated = !current_execution.delegation.empty();
			const std::string identity = delegated
				? "{}"
				: "{\"id\":" + json::quote(wrapper_name_) + ",\"kind\":\"wrapper\"}";
			const std::string root_id = delegated
				? (current_execution.root_intention_id.empty() ? current_execution.intention_id : current_execution.root_intention_id)
				: "";
			const std::string parent_id = delegated ? current_execution.intention_id : "";
            const std::string message = "{\"kind\":\"intention\",\"ts\":" + json::quote(now_rfc3339()) +
                ",\"intention\":{\"intention_id\":" + json::quote(new_id()) + ",\"await_response\":false," +
                "\"to\":{\"context\":" + json::quote(sub.target_context) + ",\"cap\":" + json::quote(sub.target_cap) +
                ",\"type\":" + json::quote(sub.target_type) + "}," +
                "\"from\":{\"context\":" + json::quote(trim_slashes(rel_ctx)) + ",\"cap\":\"matter_event\",\"type\":\"matter\"}," +
				"\"identity\":" + identity + "," +
                "\"params\":{\"event\":\"matter_written\",\"op\":\"write\",\"matter_id\":" + json::quote(matter_id) +
                ",\"substance_mode\":\"wrapper\",\"value\":" + value_raw + "}," +
				"\"correlation\":{\"root_intention_id\":" + json::quote(root_id) +
				",\"parent_intention_id\":" + json::quote(parent_id) + "}}}";
			try { send_message(message); ++notified; }
            catch (const std::exception& ex) { std::cerr << "cpp wrapper notification failed: " << ex.what() << "\n"; }
        }
        return notified;
    }

    // The target is a capacity bound in this wrapper. An absolute context is expressed relative to the wrapper root (the root
    // itself is ""); one outside the root is not local. Every wrapper language applies this rule.
    bool same_wrapper(const TransitTarget& target) const {
        if (target.type != kTypeUser || target.context.rfind("@ext_", 0) == 0) return false;
        std::string rel;
        if (!target.context.empty() && target.context.front() == '/') {
            const std::string base = trim_slashes(ctx_id_), full = trim_slashes(target.context);
            if (full == base) rel = "";
            else if (full.rfind(base + "/", 0) == 0) rel = full.substr(base.size() + 1);
            else return false;
        } else {
            rel = target_context(target.context);
        }
        return capacity_bindings_.count(make_key(rel, target.cap)) != 0;
    }

    static bool is_json_scalar(const std::string& raw) {
        const std::size_t pos = json::skip_ws(raw, 0);
        return pos >= raw.size() || (raw[pos] != '{' && raw[pos] != '[');
    }

    static bool exact_reference(const std::string& raw, const std::unordered_set<std::string>& allowed, const std::string& marker) {
        const auto entries = json::object_entries(raw);
        if (entries.empty()) return false;
        bool found = false;
        for (const auto& item : entries) { if (allowed.count(item.first) == 0) return false; if (item.first == marker) found = true; }
        return found;
    }

    static bool is_file_reference(const std::string& raw) {
        return exact_reference(raw, {"@file","format"}, "@file");
    }

    static bool is_object_reference(const std::string& raw) {
        return exact_reference(raw, {"@object","wrapper","type"}, "@object");
    }

    static bool is_matter_reference(const std::string& raw) {
        return exact_reference(raw, {"@matter","context","owner","format","consume","revision","size"}, "@matter") && json::bool_field(raw,"consume");
    }

    static bool is_transit_reference(const std::string& raw) {
        return is_file_reference(raw) || is_object_reference(raw) || is_matter_reference(raw);
    }

    static bool is_json_array(const std::string& raw) {
        const std::size_t pos = json::skip_ws(raw, 0);
        return pos < raw.size() && raw[pos] == '[';
    }

    // emit_value is emit; element is true for an element of a list, which is decided as a whole and never walked again.
    // The 64 KiB inline limit is measured as in every runtime (Wrapper.md section 17.3): a text by its UTF-8 bytes, any other value
    // by its compact UTF-8 JSON, whatever spacing or escapes the hosted code wrote.
    std::string emit_value(const std::string& value_raw, const TransitTarget& target, bool element) {
        if (is_transit_reference(value_raw)) return value_raw;
        const std::size_t first = json::skip_ws(value_raw, 0);
        const bool text = first < value_raw.size() && value_raw[first] == '"';
        if (is_json_scalar(value_raw) && !text) return value_raw;
        const std::size_t size = text ? json::text_size(value_raw) : json::encoded_size(value_raw);
        if (text && size <= kInlineLimitBytes) return value_raw;
        if (same_wrapper(target)) return post_object(value_raw);
        if (size <= kInlineLimitBytes) return value_raw;
        if (!element && is_json_array(value_raw)) {
            std::string walked;
            if (emit_list(value_raw, target, walked)) return walked;
        }
        if (target.context.rfind("@ext_", 0) == 0 || value_raw.size() > transit_max_bytes_) return create_transient_matter(value_raw, "json", target);
        return write_transit_file(value_raw, "json");
    }

    // emit_list walks a list that is too large to stay inline as a whole: each element takes the form its own size and nature
    // call for. The result is used only if it is small enough to travel inline; otherwise what was posted is released and the
    // whole list is kept, as for any large value. It reports whether the walked list was produced.
    bool emit_list(const std::string& raw, const TransitTarget& target, std::string& out) {
        const std::vector<std::string> items = json::array_items(raw);
        if (items.empty()) return false;
        std::vector<std::string> emitted, posted;
        try {
            for (const std::string& item : items) {
                std::string form = emit_value(item, target, true);
                if (form != item && is_transit_reference(form)) posted.push_back(form);
                emitted.push_back(std::move(form));
            }
        } catch (...) {
            for (const std::string& ref : posted) release_transit(ref, false);
            throw;
        }
        std::string joined = "[";
        for (std::size_t i = 0; i < emitted.size(); ++i) joined += (i == 0 ? "" : ",") + emitted[i];
        joined += "]";
        if (json::encoded_size(joined) <= kInlineLimitBytes) { out = std::move(joined); return true; }
        for (const std::string& ref : posted) release_transit(ref, false);
        return false;
    }

    std::string write_transit_file(const std::string& data, const std::string& format) {
        const std::filesystem::path path = transit_dir_ / ("transit_" + new_id() + ".bin");
        const std::filesystem::path pending = path.string() + ".tmp";
        {
            // readable by its owner only from its creation (0600), as in every runtime
            const int fd = ::open(pending.c_str(), O_WRONLY | O_CREAT | O_EXCL, 0600);
            if (fd < 0) throw std::runtime_error("cannot create transit file");
            std::size_t written = 0;
            while (written < data.size()) {
                const ssize_t n = ::write(fd, data.data() + written, data.size() - written);
                if (n < 0 && errno == EINTR) continue;
                if (n <= 0) { ::close(fd); std::filesystem::remove(pending); throw std::runtime_error("cannot write transit file"); }
                written += static_cast<std::size_t>(n);
            }
            if (::close(fd) != 0) { std::filesystem::remove(pending); throw std::runtime_error("cannot write transit file"); }
        }
        std::filesystem::rename(pending, path);
        return "{\"@file\":" + json::quote(path.string()) + ",\"format\":" + json::quote(format) + "}";
    }

    // resolve_transit resolves one parameter. A list is walked, one level: each element that is a reference is resolved as a
    // parameter would be; a list without reference is returned as it is.
    std::string resolve_transit(const std::string& raw) {
        if (!is_json_array(raw)) return resolve_one(raw);
        const std::vector<std::string> items = json::array_items(raw);
        bool has_reference = false;
        for (const std::string& item : items) if (is_transit_reference(item)) { has_reference = true; break; }
        if (!has_reference) return raw;
        std::string out = "[";
        for (std::size_t i = 0; i < items.size(); ++i) out += (i == 0 ? "" : ",") + resolve_one(items[i]);
        return out + "]";
    }

    std::string resolve_one(const std::string& raw) {
        if (is_object_reference(raw)) {
            const std::string owner = json::string_field(raw, "wrapper");
            if (owner != wrapper_name_) throw TransitError("wrong_wrapper", "object reference belongs to wrapper '" + owner + "', not '" + wrapper_name_ + "'");
            const std::string id = json::string_field(raw, "@object"); std::lock_guard<std::mutex> lock(transit_mu_);
            const auto it = transit_objects_.find(id);
            if (it == transit_objects_.end()) throw TransitError("not_found", "object '" + id + "' is not posted (already taken or never posted)");
            const std::string value = it->second; transit_objects_.erase(it); return value;
        }
        if (is_file_reference(raw)) {
            const std::filesystem::path path = checked_transit_path(json::string_field(raw, "@file"));
            const std::string data = read_transit_file(path);
            const std::string format = json::string_field(raw, "format");
            std::string value;
            if (format == "json") {
                if (!json::valid_utf8(data) || !json::valid(data)) throw TransitError("unreadable", "cannot decode transit file as json");
                value = data;
            } else if (format == "text") {
                if (!json::valid_utf8(data)) throw TransitError("unreadable", "cannot decode transit file as text: not UTF-8");
                value = json::quote(data);
            } else if (format == "bytes") {
                value = json::quote(data);
            } else {
                throw TransitError("invalid_reference", "unknown transit format '" + format + "'");
            }
            std::filesystem::remove(path); return value;
        }
        if (is_matter_reference(raw)) return consume_transient_matter(raw);
        return raw;
    }

    // checked_transit_path accepts only a transit file: an absolute path <tree>/.../tmp/wrapper_<name>/transit/transit_<id> inside
    // the instance context tree, with no symbolic link from the tree down to the file. The receiver deletes what it reads and
    // what it releases, so anything else is refused, as in every runtime (vectors/failures.json).
    std::filesystem::path checked_transit_path(const std::string& supplied) const {
        const std::filesystem::path given(supplied);
        if (!given.is_absolute()) throw TransitError("invalid_reference", "an @file reference must be an absolute path");
        const std::filesystem::path clean = given.lexically_normal();
        const std::filesystem::path dir = clean.parent_path(), work = dir.parent_path();
        if (dir.filename() != "transit" || work.filename().string().rfind("wrapper_", 0) != 0 || work.parent_path().filename() != "tmp" ||
            clean.filename().string().rfind("transit_", 0) != 0)
            throw TransitError("invalid_reference", "an @file reference must point to a transit file");
        std::error_code ec;
        std::filesystem::path root = std::filesystem::weakly_canonical(allowed_context_root_, ec);
        if (ec) root = allowed_context_root_;
        const std::filesystem::path rel = clean.lexically_relative(root.lexically_normal());
        if (rel.empty() || rel == "." || *rel.begin() == "..")
            throw TransitError("invalid_reference", "an @file reference must stay inside the instance context tree");
        std::filesystem::path current = root;
        for (const auto& part : rel) {
            current /= part;
            std::error_code status_error;
            const auto status = std::filesystem::symlink_status(current, status_error);
            if (status_error || !std::filesystem::exists(status)) break;   // what does not exist cannot be a link: reading says not_found
            if (std::filesystem::is_symlink(status)) throw TransitError("invalid_reference", "an @file reference must not contain a symbolic link");
        }
        return clean;
    }

    // read_transit_file reads a checked transit file within the configured file limit.
    std::string read_transit_file(const std::filesystem::path& path) const {
        const std::string name = path.filename().string();
        std::error_code ec;
        const auto size = std::filesystem::file_size(path, ec);
        if (ec) {
            std::error_code exists_error;
            if (!std::filesystem::exists(std::filesystem::symlink_status(path, exists_error)))
                throw TransitError("not_found", "transit file '" + name + "' does not exist (already consumed?)");
            throw TransitError("unreadable", "cannot read transit file '" + name + "'");
        }
        const auto too_large = [&](std::size_t bytes) {
            return TransitError("unsupported", "transit file is " + std::to_string(bytes) + " bytes, limit is " +
                                                   std::to_string(transit_max_bytes_) + "; use a Matter");
        };
        if (size > transit_max_bytes_) throw too_large(static_cast<std::size_t>(size));
        std::string data;
        try { data = read_file(path.string()); } catch (const std::exception&) { throw TransitError("unreadable", "cannot read transit file '" + name + "'"); }
        if (data.size() > transit_max_bytes_) throw too_large(data.size());
        return data;
    }

    std::string lease_url(const std::string& handle) const {
        std::string base=json::string_field(handle,"base_url"); while(!base.empty()&&base.back()=='/')base.pop_back();
        return base+json::string_field(handle,"path")+"?tok="+http::url_encode(json::string_field(handle,"tok"));
    }

    std::string matter_call(const std::string& context,const std::string& cap,const std::string& params) {
        if (matter_call_hook) return matter_call_hook(context, cap, params);
        OutboundParams out; out.to_context=context; out.to_cap=cap; out.to_type=kTypeMatter; out.params_raw=params; return emit_and_wait(out);
    }

    static std::string destination_context(const std::string& raw) {
        if (raw.rfind("@ext_",0)!=0) return raw.empty()?"":("/"+trim_slashes(raw));
        const std::size_t colon=raw.find(':'); if(colon==std::string::npos||colon+1>=raw.size())return "/root"; return "/"+trim_slashes(raw.substr(colon+1));
    }

    std::string create_transient_matter(const std::string& data,const std::string& format,const TransitTarget& target) {
        const long long expires=static_cast<long long>(std::time(nullptr))+static_cast<long long>(transit_ttl_seconds_);
        const std::string descriptor="{\"brique\":{\"kind\":\"matter\",\"substance_mode\":\"brique\",\"substance_type\":\"binary\",\"substance_framing\":\"bytes\",\"transient\":true,\"transient_expires_at\":"+std::to_string(expires)+"},\"objective\":{},\"functional\":{},\"subjective\":{}}";
        const std::string created=matter_call(target.context,"matter.create","{\"matter\":"+descriptor+"}");
        const std::string id=json::string_field(created,"matter_id"); long long revision=json::integer_field(created,"revision");
        if(id.empty()||revision<1)throw std::runtime_error("matter.create returned incomplete transit identity");
        const long long created_revision=revision;
        try {
            const std::string opened=matter_call(target.context,"matter.write","{\"matter_id\":"+json::quote(id)+",\"expected_revision\":"+std::to_string(revision)+",\"http_data\":true}");
            const std::string handle=json::object_field(opened,"http_data",""); if(handle.empty())throw std::runtime_error("matter.write returned no upload lease");
            const std::string committed=http_hook?http_hook("PUT",lease_url(handle),data):http::request("PUT",lease_url(handle),data,1024U*1024U).body; revision=json::integer_field(committed,"revision"); if(revision<1)throw std::runtime_error("Matter upload returned no revision");
        } catch (...) {
            try { matter_call(target.context,"matter.delete","{\"matter_id\":"+json::quote(id)+",\"expected_revision\":"+std::to_string(created_revision)+"}"); } catch (...) {}
            throw;
        }
        schedule_expiry(target.context,id,revision,static_cast<long long>(data.size()));
        return "{\"@matter\":"+json::quote(id)+",\"context\":"+json::quote(destination_context(target.context))+",\"owner\":"+json::quote(target.context)+",\"format\":"+json::quote(format)+",\"consume\":true,\"revision\":"+std::to_string(revision)+",\"size\":"+std::to_string(data.size())+"}";
    }

    std::string consume_transient_matter(const std::string& ref) {
        const std::string context=json::string_field(ref,"context"),id=json::string_field(ref,"@matter");
        const long long revision=json::integer_field(ref,"revision"),size=json::integer_field(ref,"size");
        const std::string payload=matter_call(context,"matter.read","{\"matter_id\":"+json::quote(id)+",\"read_mode\":\"brique|data\"}");
        const std::string brique=json::object_field(payload,"brique","");
        if(brique.empty()||!json::bool_field(brique,"transient")||json::integer_field(brique,"revision")!=revision)throw std::runtime_error("Matter is not the expected transient carrier");
        const std::string data_info=json::object_field(payload,"data",""); if(data_info.empty())throw std::runtime_error("matter.read returned no transit data");
        std::string data; const std::string kind=json::string_field(data_info,"kind");
        if(kind=="inline"){data=json::string_field(data_info,"bytes");if(json::string_field(data_info,"encoding")=="base64")data=base64_decode(data);}
        else if(kind=="http"){const std::string handle=json::object_field(data_info,"http","");data=http_hook?http_hook("GET",lease_url(handle),""):http::request("GET",lease_url(handle),"",static_cast<std::size_t>(size)+1).body;}
        else throw std::runtime_error("unsupported Matter data kind");
        if(static_cast<long long>(data.size())!=size)throw std::runtime_error("transient Matter size mismatch");
        const std::string value=json::string_field(ref,"format")=="json"?data:json::quote(data);
        matter_call(context,"matter.delete","{\"matter_id\":"+json::quote(id)+",\"expected_revision\":"+std::to_string(revision)+",\"expected_byte_size\":"+std::to_string(size)+"}");
        cancel_expiry(id,revision);
        return value;
    }

    void release_transit(const std::string& raw,bool received) {
        if (is_json_array(raw)) { for (const std::string& item : json::array_items(raw)) release_one(item, received); return; }
        release_one(raw, received);
    }

    void release_one(const std::string& raw,bool received) {
        try {
            if(is_object_reference(raw)){std::lock_guard<std::mutex>lock(transit_mu_);transit_objects_.erase(json::string_field(raw,"@object"));return;}
            if (is_file_reference(raw)) {
                // only a transit file is deleted: a reference that does not point to one is left alone, as when it is read
                std::filesystem::path path;
                try { path = checked_transit_path(json::string_field(raw, "@file")); } catch (const TransitError&) { return; }
                std::error_code ec; std::filesystem::remove(path, ec); return;
            }
            if(!is_matter_reference(raw))return;
            const std::string context=json::string_field(raw,received?"context":"owner"),id=json::string_field(raw,"@matter");
            const long long revision=json::integer_field(raw,"revision"),size=json::integer_field(raw,"size");
            if(received){const std::string payload=matter_call(context,"matter.read","{\"matter_id\":"+json::quote(id)+",\"read_mode\":\"brique\"}");const std::string b=json::object_field(payload,"brique","");if(!json::bool_field(b,"transient")||json::integer_field(b,"revision")!=revision)return;}
            matter_call(context,"matter.delete","{\"matter_id\":"+json::quote(id)+",\"expected_revision\":"+std::to_string(revision)+",\"expected_byte_size\":"+std::to_string(size)+"}");
            cancel_expiry(id,revision);
        } catch(const std::exception& ex){std::cerr<<"cpp transit cleanup failed: "<<ex.what()<<"\n";}
    }

    void sweep_transit_files() {
        const auto cutoff=std::filesystem::file_time_type::clock::now()-std::chrono::seconds(transit_ttl_seconds_);
        for(const auto& entry:std::filesystem::directory_iterator(transit_dir_)){if(entry.is_regular_file()&&entry.path().filename().string().rfind("transit_",0)==0&&entry.last_write_time()<cutoff){std::error_code ec;std::filesystem::remove(entry.path(),ec);}}
    }

    void start_expiry_worker() {
        std::lock_guard<std::mutex> lock(expiry_mu_);
        if (expiry_thread_.joinable()) return;
        expiry_stop_ = false;
        expiry_thread_ = std::thread([this] { expiry_loop(); });
    }

    void stop_expiry_worker() {
        { std::lock_guard<std::mutex> lock(expiry_mu_); expiry_stop_ = true; }
        expiry_cv_.notify_all();
        if (expiry_thread_.joinable() && expiry_thread_.get_id() != std::this_thread::get_id()) expiry_thread_.join();
    }

    void schedule_expiry(const std::string& owner,const std::string& id,long long revision,long long size) {
        if (transit_ttl_seconds_ == 0) return;
        { std::lock_guard<std::mutex> lock(expiry_mu_); expiring_matters_.push_back(ExpiringMatter{std::chrono::steady_clock::now()+std::chrono::seconds(transit_ttl_seconds_),owner,id,revision,size}); }
        expiry_cv_.notify_all();
    }

    void cancel_expiry(const std::string& id,long long revision) {
        std::lock_guard<std::mutex> lock(expiry_mu_);
        expiring_matters_.erase(std::remove_if(expiring_matters_.begin(),expiring_matters_.end(),[&](const auto& item){return item.id==id&&item.revision==revision;}),expiring_matters_.end());
        expiry_cv_.notify_all();
    }

    void expiry_loop() {
        while (true) {
            ExpiringMatter item;
            {
                std::unique_lock<std::mutex> lock(expiry_mu_);
                if (expiry_stop_) return;
                if (expiring_matters_.empty()) { expiry_cv_.wait(lock,[this]{return expiry_stop_||!expiring_matters_.empty();}); if(expiry_stop_)return; }
                auto earliest=std::min_element(expiring_matters_.begin(),expiring_matters_.end(),[](const auto& a,const auto& b){return a.at<b.at;});
                if (expiry_cv_.wait_until(lock,earliest->at)==std::cv_status::no_timeout) continue;
                earliest=std::min_element(expiring_matters_.begin(),expiring_matters_.end(),[](const auto& a,const auto& b){return a.at<b.at;});
                if(earliest->at>std::chrono::steady_clock::now())continue;
                item=*earliest; expiring_matters_.erase(earliest);
            }
            try { matter_call(item.owner,"matter.delete","{\"matter_id\":"+json::quote(item.id)+",\"expected_revision\":"+std::to_string(item.revision)+",\"expected_byte_size\":"+std::to_string(item.size)+"}"); }
            catch(const std::exception&) { /* already consumed or remote cleanup unavailable */ }
        }
    }

    std::string target_context(const std::string& raw_context) const {
        const std::string prefix = "@wrapper_" + wrapper_name_ + ":/";
        if (raw_context.rfind(prefix, 0) == 0) {
            return trim_slashes(raw_context.substr(prefix.size()));
        }
        return trim_slashes(raw_context);
    }

    std::string response_from_context(const std::string& raw_context) const {
        const std::string prefix = "@wrapper_" + wrapper_name_ + ":/";
        if (raw_context.rfind(prefix, 0) == 0) {
            return trim_slashes(raw_context.substr(prefix.size()));
        }
        return "";
    }

    static std::string trim_slashes(std::string value) {
        while (!value.empty() && value.front() == '/') {
            value.erase(value.begin());
        }
        while (!value.empty() && value.back() == '/') {
            value.pop_back();
        }
        return value;
    }

    std::string wrapper_ready_message() const {
        return "{"
               "\"kind\":\"intention\","
               "\"ts\":" + json::quote(now_rfc3339()) + ","
               "\"intention\":{"
               "\"intention_id\":" + json::quote(new_id()) + ","
               "\"await_response\":false,"
               "\"to\":{"
               "\"context\":" + json::quote(ctx_id_) + ","
               "\"cap\":\"wrapper_ready\","
               "\"type\":\"execution\""
               "},"
               "\"from\":{"
               "\"context\":\"\","
               "\"cap\":\"\","
               "\"type\":\"execution\""
               "},"
               "\"identity\":{"
               "\"id\":" + json::quote(wrapper_name_) + ","
               "\"kind\":\"wrapper\""
               "},"
               "\"params\":{"
               "\"wrapper\":" + json::quote(wrapper_name_) +
               "},"
               "\"correlation\":{"
               "\"root_intention_id\":\"\","
               "\"parent_intention_id\":\"\""
               "}"
               "}"
               "}";
    }

	void send_message(const std::string& message, std::string delegation = "") {
		if (delegation.empty()) delegation = current_execution.delegation;
		if (send_hook) {
			send_hook(message);
			return;
		}
		if (delegation.empty()) {
			transport_.send_text(message);
			return;
		}
		transport_.send_text("{\"brique_wrapper_frame\":\"brique.wrapper/1\",\"message\":" + message +
			",\"delegation\":" + json::quote(delegation) + "}");
	}

    std::string ok_response(
        const std::string& intention_id,
        const std::string& to_raw,
        const std::string& cap,
        const std::string& type,
        const std::string& to_context_raw,
        const std::string& payload_raw
    ) const {
		const std::string identity = current_execution.delegation.empty()
			? "{\"id\":" + json::quote(wrapper_name_) + ",\"kind\":\"wrapper\"}"
			: "{}";
        return "{"
               "\"kind\":\"response\","
               "\"ts\":" + json::quote(now_rfc3339()) + ","
               "\"response\":{"
               "\"intention_id\":" + json::quote(intention_id) + ","
               "\"to\":" + to_raw + ","
               "\"from\":{"
               "\"context\":" + json::quote(response_from_context(to_context_raw)) + ","
               "\"cap\":" + json::quote(cap) + ","
               "\"type\":" + json::quote(type) +
               "},"
			   "\"identity\":" + identity + ","
               "\"status\":\"ok\","
               "\"payload\":" + payload_raw +
               "}"
               "}";
    }

    std::string error_response(
        const std::string& intention_id,
        const std::string& to_raw,
        const std::string& cap,
        const std::string& type,
        const std::string& to_context_raw,
        const std::string& code,
        const std::string& message,
        const std::string& details_raw
    ) const {
		const std::string identity = current_execution.delegation.empty()
			? "{\"id\":" + json::quote(wrapper_name_) + ",\"kind\":\"wrapper\"}"
			: "{}";
        return "{"
               "\"kind\":\"response\","
               "\"ts\":" + json::quote(now_rfc3339()) + ","
               "\"response\":{"
               "\"intention_id\":" + json::quote(intention_id) + ","
               "\"to\":" + to_raw + ","
               "\"from\":{"
               "\"context\":" + json::quote(response_from_context(to_context_raw)) + ","
               "\"cap\":" + json::quote(cap) + ","
               "\"type\":" + json::quote(type) +
               "},"
			   "\"identity\":" + identity + ","
               "\"status\":\"error\","
               "\"error\":{"
               "\"origin\":\"wrapper\","
               "\"code\":" + json::quote(code) + ","
               "\"message\":" + json::quote(message) + ","
               "\"details\":" + details_raw +
               "}"
               "}"
               "}";
    }
};

// Acknowledge the capacity being executed as long-running for the length of the scope: a "running" at once, then one every BRIQUE_HEARTBEAT_MS.
//
//     wrapper::Keepalive alive(runtime);
//
// The heartbeat belongs to the one who writes the capacity, on purpose: it is sent from a thread of its own, so it would go on saying "running"
// for a handler that is stuck, and the budget would no longer protect the caller. The library gives the means, not a heartbeat of its own.
class Keepalive {
public:
    // `notify` says "running" (Runtime::notify_running for a capacity); it is called now and then every period_ms (BRIQUE_HEARTBEAT_MS by default).
    explicit Keepalive(std::function<void()> notify, long long period_ms = 0)
        : notify_(std::move(notify)), context_(current_execution),
          period_(std::chrono::milliseconds(period_ms > 0 ? period_ms : setting_value("BRIQUE_HEARTBEAT_MS"))) {
        notify_();
        thread_ = std::thread([this] {
            const ExecutionContextGuard guard(context_);     // the heartbeat belongs to this very call
            std::unique_lock<std::mutex> lock(mu_);
            while (!cv_.wait_for(lock, period_, [this] { return stop_; })) {
                lock.unlock();
                try { notify_(); } catch (...) {}
                lock.lock();
            }
        });
    }
    explicit Keepalive(Runtime& runtime, long long period_ms = 0) : Keepalive([&runtime] { runtime.notify_running(); }, period_ms) {}
    ~Keepalive() {
        { std::lock_guard<std::mutex> lock(mu_); stop_ = true; }
        cv_.notify_all();
        if (thread_.joinable()) thread_.join();
    }
    Keepalive(const Keepalive&) = delete;
    Keepalive& operator=(const Keepalive&) = delete;

private:
    std::function<void()> notify_;
    ExecutionContext context_;
    std::chrono::milliseconds period_;
    std::mutex mu_;
    std::condition_variable cv_;
    bool stop_ = false;
    std::thread thread_;
};

}  // namespace wrapper

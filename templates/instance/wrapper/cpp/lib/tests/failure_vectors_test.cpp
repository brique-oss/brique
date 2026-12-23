// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.
//
// The shared corpus of parameter failures (templates/instance/wrapper/vectors/failures.json): this runtime must agree with the
// Python, Go and Rust ones. Build and run from cpp/lib:
//   c++ -std=c++17 -pthread -Wall -Wextra -pedantic -I. tests/failure_vectors_test.cpp -lcurl -o failure_vectors_test
//   ./failure_vectors_test

#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <sstream>
#include <string>
#include <vector>

#include "../wrapper/json.hpp"
#include "../wrapper/runtime.hpp"
#include "test_platform.hpp"

namespace json = wrapper::json;

static int failures = 0;

static void fail(const std::string& what) {
    std::cerr << "FAIL " << what << "\n";
    ++failures;
}

static std::string compact(const std::string& raw) {
    std::string out;
    bool in_string = false, escaped = false;
    for (char c : raw) {
        if (in_string) {
            out += c;
            if (escaped) escaped = false;
            else if (c == '\\') escaped = true;
            else if (c == '"') in_string = false;
            continue;
        }
        if (c == '"') { in_string = true; out += c; continue; }
        if (std::isspace(static_cast<unsigned char>(c)) == 0) out += c;
    }
    return out;
}

static std::string replace_all(std::string text, const std::string& from, const std::string& to) {
    for (std::size_t at = text.find(from); at != std::string::npos; at = text.find(from, at + to.size())) text.replace(at, from.size(), to);
    return text;
}

static std::string string_of(const std::string& raw) { return json::parse_string_literal(raw, json::skip_ws(raw, 0)); }

static std::filesystem::path fresh(const std::string& label) {
    const std::filesystem::path dir = std::filesystem::temp_directory_path() / ("brique_cpp_failures_" + label + "_" + wrapper::new_id());
    std::filesystem::create_directories(dir);
    return std::filesystem::canonical(dir);
}

// An instance whose boundary context is /root (a canonical directory), and a directory outside it.
struct Instance {
    std::filesystem::path root = fresh("root"), outside = fresh("outside");
    std::filesystem::path transit;

    explicit Instance(const std::string& wrapper_name) {
        transit = root / "tmp" / ("wrapper_" + wrapper_name) / "transit";
        { std::ofstream(root / "context.json") << "{}"; }
        test::set_env("BRIQUE_CTX_DIR", root.string());
        test::set_env("BRIQUE_CTX_ID", "/root");
        test::set_env("BRIQUE_WRAPPER_NAME", wrapper_name.c_str());
    }
    ~Instance() {
        std::error_code ec;
        std::filesystem::remove_all(root, ec);
        std::filesystem::remove_all(outside, ec);
    }

    std::string path(const std::string& templ) const {
        return replace_all(replace_all(replace_all(templ, "{transit}", transit.string()), "{root}", root.string()), "{outside}", outside.string());
    }

    void prepare(const std::string& item) const {
        for (const auto& entry : json::object_entries(json::object_field(item, "create"))) {
            const std::filesystem::path target = path(entry.first);
            std::filesystem::create_directories(target.parent_path());
            std::string data;
            if (json::has_key(entry.second, "hex")) {
                std::string hex;
                for (char c : json::string_field(entry.second, "hex")) if (c != ' ') hex += c;
                for (std::size_t i = 0; i + 1 < hex.size(); i += 2) data += static_cast<char>(std::stoi(hex.substr(i, 2), nullptr, 16));
            } else {
                data = json::string_field(entry.second, "text");
            }
            std::ofstream(target, std::ios::binary) << data;
        }
        for (const auto& entry : json::object_entries(json::object_field(item, "link"))) {
            const std::filesystem::path link = path(entry.first);
            std::filesystem::create_directories(link.parent_path());
            std::filesystem::create_symlink(path(string_of(entry.second)), link);
        }
    }

    std::string reference(const std::string& item) const {
        std::string out = "{";
        bool first = true;
        for (const auto& entry : json::object_entries(json::object_field(item, "ref"))) {
            const std::size_t p = json::skip_ws(entry.second, 0);
            const std::string value = entry.second[p] == '"' ? json::quote(path(string_of(entry.second))) : entry.second;
            out += (first ? "" : ",") + json::quote(entry.first) + ":" + value;
            first = false;
        }
        return out + "}";
    }
};

static void check_failure(const std::string& name, const wrapper::TransitError& error, const std::string& expect) {
    if (error.reason() != json::string_field(expect, "reason")) fail(name + ": reason " + error.reason() + " (" + error.what() + ")");
    if (error.code() != json::string_field(expect, "code")) fail(name + ": code " + error.code());
}

int main() {
    const char* override_path = std::getenv("BRIQUE_FAILURE_VECTORS");
    std::ifstream input(override_path != nullptr ? override_path : "../../vectors/failures.json");
    if (!input.good()) input.open("../../../vectors/failures.json");
    if (!input.good()) { std::cerr << "failures.json not found\n"; return 2; }
    std::stringstream buffer;
    buffer << input.rdbuf();
    const std::string corpus = buffer.str();
    const std::string wrapper_name = json::string_field(corpus, "wrapper");

    std::vector<std::string> cases = json::array_items(json::array_field(corpus, "object"));
    for (const auto& item : json::array_items(json::array_field(corpus, "file"))) cases.push_back(item);
    for (const auto& item : cases) {
        const std::string name = json::string_field(item, "name");
        Instance instance(wrapper_name);
        wrapper::Runtime runtime;
        runtime.register_bindings(wrapper::BindingsFragment{});
        instance.prepare(item);
        const std::string reference = instance.reference(item);
        if (json::has_key(item, "value")) {
            try {
                const std::string value = runtime.resolve(reference);
                if (compact(value) != compact(json::raw_field(item, "value"))) fail(name + ": got " + value);
                if (std::filesystem::exists(std::filesystem::symlink_status(json::string_field(reference, "@file"))))
                    fail(name + ": the file read is not deleted");
            } catch (const std::exception& error) {
                fail(name + ": " + error.what());
            }
        } else {
            try {
                runtime.resolve(reference);
                fail(name + ": resolved");
            } catch (const wrapper::TransitError& error) {
                check_failure(name, error, json::object_field(item, "expect"));
            } catch (const std::exception& error) {
                fail(name + ": untyped error " + error.what());
            }
        }
        const std::vector<std::string> kept = json::array_items(json::array_field(item, "kept"));
        if (!kept.empty()) runtime.release(reference, true);           // a received parameter the capacity did not read
        for (const auto& path : kept) {
            if (!std::filesystem::exists(std::filesystem::symlink_status(instance.path(string_of(path))))) fail(name + ": " + path + " is not kept");
        }
    }

    for (const auto& item : json::array_items(json::array_field(corpus, "parameter"))) {
        const std::string name = json::string_field(item, "name");
        Instance instance(wrapper_name);
        wrapper::Runtime runtime;
        runtime.register_bindings(wrapper::BindingsFragment{});
        wrapper::ParamsView params(json::object_field(item, "params"), [&](const std::string& raw) { return runtime.resolve(raw); });
        try {
            params.value(json::string_field(item, "get"));
            fail(name + ": resolved");
        } catch (const wrapper::TransitError& error) {
            check_failure(name, error, json::object_field(item, "expect"));
        } catch (const std::exception& error) {
            fail(name + ": untyped error " + error.what());
        }
    }

    if (failures != 0) return 1;
    std::cout << "failure vectors: " << cases.size() << " references and the parameters agree\n";
    return 0;
}

#pragma once

#include <cctype>
#include <cstdlib>
#include <sstream>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

namespace wrapper::json {

inline std::string quote(const std::string& input) {
    std::ostringstream out;
    out << '"';
    for (unsigned char ch : input) {
        switch (ch) {
            case '\\':
                out << "\\\\";
                break;
            case '"':
                out << "\\\"";
                break;
            case '\b':
                out << "\\b";
                break;
            case '\f':
                out << "\\f";
                break;
            case '\n':
                out << "\\n";
                break;
            case '\r':
                out << "\\r";
                break;
            case '\t':
                out << "\\t";
                break;
            default:
                if (ch < 0x20) {
                    static const char* hex = "0123456789abcdef";
                    out << "\\u00" << hex[(ch >> 4) & 0xF] << hex[ch & 0xF];
                } else {
                    out << static_cast<char>(ch);
                }
                break;
        }
    }
    out << '"';
    return out.str();
}

inline std::size_t skip_ws(const std::string& raw, std::size_t pos) {
    while (pos < raw.size() && std::isspace(static_cast<unsigned char>(raw[pos])) != 0) {
        ++pos;
    }
    return pos;
}

inline std::size_t find_key(const std::string& raw, const std::string& key) {
    const std::string needle = quote(key);
    std::size_t pos = 0;
    while ((pos = raw.find(needle, pos)) != std::string::npos) {
        std::size_t colon = skip_ws(raw, pos + needle.size());
        if (colon < raw.size() && raw[colon] == ':') {
            return colon + 1;
        }
        pos += needle.size();
    }
    return std::string::npos;
}

inline std::string parse_string_literal(const std::string& raw, std::size_t quote_pos) {
    if (quote_pos >= raw.size() || raw[quote_pos] != '"') {
        throw std::runtime_error("expected json string literal");
    }
    std::string out;
    bool escape = false;
    for (std::size_t i = quote_pos + 1; i < raw.size(); ++i) {
        char ch = raw[i];
        if (escape) {
            switch (ch) {
                case '"':
                case '\\':
                case '/':
                    out.push_back(ch);
                    break;
                case 'b':
                    out.push_back('\b');
                    break;
                case 'f':
                    out.push_back('\f');
                    break;
                case 'n':
                    out.push_back('\n');
                    break;
                case 'r':
                    out.push_back('\r');
                    break;
                case 't':
                    out.push_back('\t');
                    break;
                default:
                    out.push_back(ch);
                    break;
            }
            escape = false;
            continue;
        }
        if (ch == '\\') {
            escape = true;
            continue;
        }
        if (ch == '"') {
            return out;
        }
        out.push_back(ch);
    }
    throw std::runtime_error("unterminated json string literal");
}

inline std::size_t match_balanced(const std::string& raw, std::size_t start, char open_ch, char close_ch) {
    if (start >= raw.size() || raw[start] != open_ch) {
        throw std::runtime_error("json balanced match start mismatch");
    }
    bool in_string = false;
    bool escape = false;
    int depth = 0;
    for (std::size_t i = start; i < raw.size(); ++i) {
        char ch = raw[i];
        if (in_string) {
            if (escape) {
                escape = false;
                continue;
            }
            if (ch == '\\') {
                escape = true;
                continue;
            }
            if (ch == '"') {
                in_string = false;
            }
            continue;
        }
        if (ch == '"') {
            in_string = true;
            continue;
        }
        if (ch == open_ch) {
            ++depth;
            continue;
        }
        if (ch == close_ch) {
            --depth;
            if (depth == 0) {
                return i;
            }
        }
    }
    throw std::runtime_error("unterminated balanced json fragment");
}

inline std::string object_field(const std::string& raw, const std::string& key, const std::string& fallback = "{}") {
    std::size_t pos = find_key(raw, key);
    if (pos == std::string::npos) {
        return fallback;
    }
    pos = skip_ws(raw, pos);
    if (pos >= raw.size() || raw[pos] != '{') {
        return fallback;
    }
    const std::size_t end = match_balanced(raw, pos, '{', '}');
    return raw.substr(pos, end - pos + 1);
}

inline std::string array_field(const std::string& raw, const std::string& key, const std::string& fallback = "[]") {
    std::size_t pos = find_key(raw, key);
    if (pos == std::string::npos) {
        return fallback;
    }
    pos = skip_ws(raw, pos);
    if (pos >= raw.size() || raw[pos] != '[') {
        return fallback;
    }
    const std::size_t end = match_balanced(raw, pos, '[', ']');
    return raw.substr(pos, end - pos + 1);
}

inline std::string string_field(const std::string& raw, const std::string& key, const std::string& fallback = "") {
    std::size_t pos = find_key(raw, key);
    if (pos == std::string::npos) {
        return fallback;
    }
    pos = skip_ws(raw, pos);
    if (pos >= raw.size() || raw[pos] != '"') {
        return fallback;
    }
    try {
        return parse_string_literal(raw, pos);
    } catch (...) {
        return fallback;
    }
}

inline std::string raw_field(const std::string& raw, const std::string& key, const std::string& fallback = "null") {
    std::size_t pos = find_key(raw, key);
    if (pos == std::string::npos) {
        return fallback;
    }
    pos = skip_ws(raw, pos);
    if (pos >= raw.size()) {
        return fallback;
    }
    if (raw[pos] == '{') {
        const std::size_t end = match_balanced(raw, pos, '{', '}');
        return raw.substr(pos, end - pos + 1);
    }
    if (raw[pos] == '[') {
        const std::size_t end = match_balanced(raw, pos, '[', ']');
        return raw.substr(pos, end - pos + 1);
    }
    if (raw[pos] == '"') {
        bool escape = false;
        for (std::size_t i = pos + 1; i < raw.size(); ++i) {
            if (escape) { escape = false; continue; }
            if (raw[i] == '\\') { escape = true; continue; }
            if (raw[i] == '"') { return raw.substr(pos, i - pos + 1); }
        }
        return fallback;
    }
    std::size_t end = pos;
    while (end < raw.size() && raw[end] != ',' && raw[end] != '}' && raw[end] != ']') {
        ++end;
    }
    while (end > pos && std::isspace(static_cast<unsigned char>(raw[end - 1])) != 0) {
        --end;
    }
    return raw.substr(pos, end - pos);
}

inline bool has_key(const std::string& raw, const std::string& key) {
    return find_key(raw, key) != std::string::npos;
}

inline long long integer_field(const std::string& raw, const std::string& key, long long fallback = 0) {
    const std::string value = raw_field(raw, key, "");
    if (value.empty()) return fallback;
    try {
        std::size_t used = 0;
        const long long parsed = std::stoll(value, &used);
        return used == value.size() ? parsed : fallback;
    } catch (...) {
        return fallback;
    }
}

inline bool bool_field(const std::string& raw, const std::string& key, bool fallback = false) {
    const std::string value = raw_field(raw, key, "");
    if (value == "true") return true;
    if (value == "false") return false;
    return fallback;
}

inline std::vector<std::pair<std::string, std::string>> object_entries(const std::string& raw) {
    std::vector<std::pair<std::string, std::string>> out;
    std::size_t pos = skip_ws(raw, 0);
    if (pos >= raw.size() || raw[pos] != '{') return out;
    ++pos;
    while (pos < raw.size()) {
        pos = skip_ws(raw, pos);
        if (pos >= raw.size() || raw[pos] == '}') break;
        if (raw[pos] != '"') throw std::runtime_error("invalid json object key");
        const std::string key = parse_string_literal(raw, pos);
        bool escape = false; ++pos;
        while (pos < raw.size()) { if (escape) escape=false; else if (raw[pos]=='\\') escape=true; else if (raw[pos]=='"') { ++pos; break; } ++pos; }
        pos = skip_ws(raw, pos); if (pos >= raw.size() || raw[pos] != ':') throw std::runtime_error("invalid json object separator");
        ++pos; pos = skip_ws(raw, pos); const std::size_t start = pos;
        if (pos < raw.size() && raw[pos] == '{') pos = match_balanced(raw, pos, '{', '}') + 1;
        else if (pos < raw.size() && raw[pos] == '[') pos = match_balanced(raw, pos, '[', ']') + 1;
        else if (pos < raw.size() && raw[pos] == '"') { bool escaped=false; ++pos; while(pos<raw.size()){if(escaped)escaped=false;else if(raw[pos]=='\\')escaped=true;else if(raw[pos]=='"'){++pos;break;}++pos;} }
        else { while (pos < raw.size() && raw[pos] != ',' && raw[pos] != '}') ++pos; }
        std::size_t end = pos; while (end > start && std::isspace(static_cast<unsigned char>(raw[end-1]))) --end;
        out.emplace_back(key, raw.substr(start, end-start));
        pos = skip_ws(raw, pos); if (pos < raw.size() && raw[pos] == ',') ++pos;
    }
    return out;
}

// array_items returns the top-level elements of a JSON array, each as raw JSON.
inline std::vector<std::string> array_items(const std::string& raw) {
    std::vector<std::string> out;
    std::size_t pos = skip_ws(raw, 0);
    if (pos >= raw.size() || raw[pos] != '[') return out;
    ++pos;
    while (pos < raw.size()) {
        pos = skip_ws(raw, pos);
        if (pos >= raw.size() || raw[pos] == ']') break;
        const std::size_t start = pos;
        if (raw[pos] == '{') pos = match_balanced(raw, pos, '{', '}') + 1;
        else if (raw[pos] == '[') pos = match_balanced(raw, pos, '[', ']') + 1;
        else if (raw[pos] == '"') {
            bool escaped = false; ++pos;
            while (pos < raw.size()) { if (escaped) escaped = false; else if (raw[pos] == '\\') escaped = true; else if (raw[pos] == '"') { ++pos; break; } ++pos; }
        } else {
            while (pos < raw.size() && raw[pos] != ',' && raw[pos] != ']') ++pos;
        }
        std::size_t end = pos;
        while (end > start && std::isspace(static_cast<unsigned char>(raw[end - 1])) != 0) --end;
        out.push_back(raw.substr(start, end - start));
        pos = skip_ws(raw, pos);
        if (pos < raw.size() && raw[pos] == ',') ++pos;
    }
    return out;
}

// valid_utf8 reports whether text is well-formed UTF-8: no overlong form, no surrogate, nothing above U+10FFFF.
inline bool valid_utf8(const std::string& text) {
    std::size_t i = 0;
    while (i < text.size()) {
        const unsigned char c = static_cast<unsigned char>(text[i]);
        std::size_t extra = 0;
        unsigned long code = 0, minimum = 0;
        if (c < 0x80) { ++i; continue; }
        if ((c & 0xE0) == 0xC0) { extra = 1; code = c & 0x1F; minimum = 0x80; }
        else if ((c & 0xF0) == 0xE0) { extra = 2; code = c & 0x0F; minimum = 0x800; }
        else if ((c & 0xF8) == 0xF0) { extra = 3; code = c & 0x07; minimum = 0x10000; }
        else return false;
        if (i + extra >= text.size()) return false;            // the sequence is cut short
        for (std::size_t k = 1; k <= extra; ++k) {
            const unsigned char next = static_cast<unsigned char>(text[i + k]);
            if ((next & 0xC0) != 0x80) return false;
            code = (code << 6) | (next & 0x3F);
        }
        if (code < minimum || code > 0x10FFFF || (code >= 0xD800 && code <= 0xDFFF)) return false;
        i += extra + 1;
    }
    return true;
}

namespace detail {

inline bool valid_value(const std::string& raw, std::size_t& pos, int depth);

inline bool valid_string(const std::string& raw, std::size_t& pos) {
    if (pos >= raw.size() || raw[pos] != '"') return false;
    ++pos;
    while (pos < raw.size()) {
        const unsigned char c = static_cast<unsigned char>(raw[pos]);
        if (c == '"') { ++pos; return true; }
        if (c < 0x20) return false;
        if (c == '\\') {
            ++pos;
            if (pos >= raw.size()) return false;
            const char escape = raw[pos];
            if (escape == 'u') {
                for (std::size_t k = 1; k <= 4; ++k) {
                    if (pos + k >= raw.size() || std::isxdigit(static_cast<unsigned char>(raw[pos + k])) == 0) return false;
                }
                pos += 5;
                continue;
            }
            if (std::string("\"\\/bfnrt").find(escape) == std::string::npos) return false;
        }
        ++pos;
    }
    return false;
}

inline bool valid_digits(const std::string& raw, std::size_t& pos) {
    const std::size_t start = pos;
    while (pos < raw.size() && std::isdigit(static_cast<unsigned char>(raw[pos])) != 0) ++pos;
    return pos > start;
}

inline bool valid_number(const std::string& raw, std::size_t& pos) {
    if (pos < raw.size() && raw[pos] == '-') ++pos;
    if (pos < raw.size() && raw[pos] == '0') ++pos;
    else if (!valid_digits(raw, pos)) return false;
    if (pos < raw.size() && raw[pos] == '.') { ++pos; if (!valid_digits(raw, pos)) return false; }
    if (pos < raw.size() && (raw[pos] == 'e' || raw[pos] == 'E')) {
        ++pos;
        if (pos < raw.size() && (raw[pos] == '+' || raw[pos] == '-')) ++pos;
        if (!valid_digits(raw, pos)) return false;
    }
    return true;
}

inline bool valid_value(const std::string& raw, std::size_t& pos, int depth) {
    if (depth > 512) return false;
    pos = skip_ws(raw, pos);
    if (pos >= raw.size()) return false;
    const char c = raw[pos];
    if (c == '{' || c == '[') {
        const char close = c == '{' ? '}' : ']';
        pos = skip_ws(raw, pos + 1);
        if (pos < raw.size() && raw[pos] == close) { ++pos; return true; }
        while (true) {
            if (c == '{') {
                pos = skip_ws(raw, pos);
                if (!valid_string(raw, pos)) return false;
                pos = skip_ws(raw, pos);
                if (pos >= raw.size() || raw[pos] != ':') return false;
                ++pos;
            }
            if (!valid_value(raw, pos, depth + 1)) return false;
            pos = skip_ws(raw, pos);
            if (pos >= raw.size()) return false;
            if (raw[pos] == close) { ++pos; return true; }
            if (raw[pos] != ',') return false;
            ++pos;
        }
    }
    if (c == '"') return valid_string(raw, pos);
    for (const char* word : {"true", "false", "null"}) {
        const std::string literal(word);
        if (raw.compare(pos, literal.size(), literal) == 0) { pos += literal.size(); return true; }
    }
    return valid_number(raw, pos);
}

}  // namespace detail

// valid reports whether raw is exactly one JSON text (RFC 8259), whitespace around it allowed.
inline bool valid(const std::string& raw) {
    std::size_t pos = 0;
    if (!detail::valid_value(raw, pos, 0)) return false;
    return skip_ws(raw, pos) == raw.size();
}

namespace detail {

inline std::size_t utf8_length(unsigned long code) { return code < 0x80 ? 1 : code < 0x800 ? 2 : code < 0x10000 ? 3 : 4; }

// string_size walks the string literal at raw[pos] (its opening quote) and returns the size of its content in the reference
// serialization (escaped: true) or as decoded UTF-8 text (escaped: false); pos ends after the closing quote.
inline std::size_t string_size(const std::string& raw, std::size_t& pos, bool escaped) {
    std::size_t size = 0;
    ++pos;
    const auto code_size = [&](unsigned long code) -> std::size_t {
        if (!escaped) return utf8_length(code);
        if (code == '"' || code == '\\' || code == '\b' || code == '\f' || code == '\n' || code == '\r' || code == '\t') return 2;
        if (code < 0x20) return 6;
        return utf8_length(code);
    };
    while (pos < raw.size() && raw[pos] != '"') {
        const unsigned char c = static_cast<unsigned char>(raw[pos]);
        if (c != '\\') {
            size += c < 0x20 ? code_size(c) : 1;   // a byte of UTF-8 text stays as it is
            ++pos;
            continue;
        }
        if (pos + 1 >= raw.size()) break;
        const char e = raw[pos + 1];
        if (e != 'u') {
            const unsigned long code = e == 'b' ? '\b' : e == 'f' ? '\f' : e == 'n' ? '\n' : e == 'r' ? '\r' : e == 't' ? '\t' : static_cast<unsigned char>(e);
            size += code_size(code);
            pos += 2;
            continue;
        }
        unsigned long code = std::strtoul(raw.substr(pos + 2, 4).c_str(), nullptr, 16);
        pos += 6;
        if (code >= 0xD800 && code <= 0xDBFF && pos + 5 < raw.size() && raw[pos] == '\\' && raw[pos + 1] == 'u') {
            const unsigned long low = std::strtoul(raw.substr(pos + 2, 4).c_str(), nullptr, 16);
            if (low >= 0xDC00 && low <= 0xDFFF) {
                code = 0x10000 + ((code - 0xD800) << 10) + (low - 0xDC00);
                pos += 6;
            }
        }
        size += code_size(code);
    }
    if (pos < raw.size()) ++pos;
    return size;
}

}  // namespace detail

// encoded_size is the size of a JSON text in the reference serialization every runtime measures its 64 KiB inline limit on
// (Wrapper.md section 17.3): compact JSON in UTF-8, without ASCII or HTML escaping, a string escaping only the quote, the
// backslash and the control characters (\b \f \n \r \t in two bytes, the others as \u00XX). Whitespace outside strings and
// escapes the author chose (中, \/) do not count.
inline std::size_t encoded_size(const std::string& raw) {
    std::size_t size = 0;
    for (std::size_t pos = 0; pos < raw.size();) {
        const unsigned char c = static_cast<unsigned char>(raw[pos]);
        if (c == '"') {
            size += 2 + detail::string_size(raw, pos, true);
        } else {
            if (std::isspace(c) == 0) ++size;
            ++pos;
        }
    }
    return size;
}

// text_size is the size of a JSON string as text: its decoded UTF-8 bytes, which is how every runtime measures a text value.
inline std::size_t text_size(const std::string& raw) {
    std::size_t pos = skip_ws(raw, 0);
    if (pos >= raw.size() || raw[pos] != '"') return encoded_size(raw);
    return detail::string_size(raw, pos, false);
}

}  // namespace wrapper::json

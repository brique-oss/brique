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

#include <cstddef>

namespace wrapper {

inline constexpr const char* kKindIntention = "intention";
inline constexpr const char* kKindResponse = "response";

inline constexpr const char* kTypeExecution = "execution";
inline constexpr const char* kTypeUser = "user";
inline constexpr const char* kTypeMatter = "matter";

inline constexpr const char* kStatusOk = "ok";
inline constexpr const char* kStatusError = "error";

inline constexpr const char* kCapWrapperReady = "wrapper_ready";
inline constexpr const char* kCapWrapperStop = "wrapper_stop";
inline constexpr const char* kCapMatterRead = "matter.read";

// A parameter or result travels inline up to 64 KiB, measured as in every runtime (Wrapper.md section 17.3): a text by its UTF-8
// bytes, any other value by its compact UTF-8 JSON.
inline constexpr std::size_t kInlineLimitBytes = 64U * 1024U;
inline constexpr const char* kCapMatterWrite = "matter.write";
inline constexpr const char* kCapMatterSubscribe = "matter.subscribe";
inline constexpr const char* kCapMatterUnsubscribe = "matter.unsubscribe";

}  // namespace wrapper

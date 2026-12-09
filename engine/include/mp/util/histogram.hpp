#pragma once

// Fixed memory latency histogram: 8 linear sub-buckets per power of two, so a
// reported percentile is at most 12.5% above the true value.

#include <algorithm>
#include <array>
#include <bit>
#include <cstdint>

#include "mp/domain/types.hpp"

namespace mp {

class LatencyHistogram {
 public:
  void record(std::uint64_t nanos) {
    ++buckets_[index(nanos)];
    ++count_;
    sum_ += nanos;
    max_ = std::max(max_, nanos);
  }

  [[nodiscard]] std::uint64_t quantile(double q) const {
    if (count_ == 0) return 0;
    const auto target = std::max<std::uint64_t>(
        1, static_cast<std::uint64_t>(q * static_cast<double>(count_) + 0.5));
    std::uint64_t seen = 0;
    for (std::size_t i = 0; i < buckets_.size(); ++i) {
      seen += buckets_[i];
      if (seen >= target) return std::min(upper_bound(i), max_);
    }
    return max_;
  }

  void summarise(pb::LatencySummary* out) const {
    out->set_count(count_);
    out->set_sum_nanos(sum_);
    out->set_p50_nanos(quantile(0.50));
    out->set_p95_nanos(quantile(0.95));
    out->set_p99_nanos(quantile(0.99));
    out->set_max_nanos(max_);
  }

 private:
  static constexpr int kSubBits = 3;

  static std::size_t index(std::uint64_t value) {
    if (value < (1U << kSubBits)) return static_cast<std::size_t>(value);
    const int exponent = std::bit_width(value) - 1;
    const auto sub = (value >> (exponent - kSubBits)) & ((1U << kSubBits) - 1);
    return static_cast<std::size_t>(((exponent - kSubBits + 1) << kSubBits) + sub);
  }

  static std::uint64_t upper_bound(std::size_t i) {
    if (i < (1U << kSubBits)) return i;
    const int exponent = static_cast<int>(i >> kSubBits) + kSubBits - 1;
    const std::uint64_t sub = i & ((1U << kSubBits) - 1);
    return (std::uint64_t{1} << exponent) + ((sub + 1) << (exponent - kSubBits)) - 1;
  }

  std::array<std::uint64_t, 512> buckets_{};
  std::uint64_t count_ = 0;
  std::uint64_t sum_ = 0;
  std::uint64_t max_ = 0;
};

}  // namespace mp

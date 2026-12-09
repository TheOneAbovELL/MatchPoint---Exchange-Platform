#pragma once

#include <cstdint>
#include <list>
#include <string>

#include "engine/v1/engine.pb.h"

namespace mp {

namespace pb = ::matchpoint::engine::v1;

using Price = std::int64_t;     // minor currency units
using Quantity = std::int64_t;  // whole units
using Money = std::int64_t;     // minor currency units
using OrderId = std::uint64_t;
using Sequence = std::uint64_t;

inline constexpr const char* kCashAsset = "CASH";
// Counterparty of deposits. It is the only account allowed to go negative.
inline constexpr const char* kSystemAccount = "SYSTEM";
inline constexpr const char* kCurrency = "SIM";

// Bounds that keep every price * quantity product far away from int64 overflow.
inline constexpr Price kMaxPrice = 100'000'000;      // 1,000,000.00
inline constexpr Quantity kMaxQuantity = 1'000'000;  // per order
inline constexpr Money kMaxCashPerAccount = 1'000'000'000'000'000;

struct Order {
  OrderId id = 0;
  std::string account_id;
  std::string instrument;
  std::string client_order_id;
  pb::Side side = pb::SIDE_UNSPECIFIED;
  pb::OrderType type = pb::ORDER_TYPE_UNSPECIFIED;
  pb::TimeInForce tif = pb::TIME_IN_FORCE_UNSPECIFIED;
  Price limit_price = 0;
  Quantity quantity = 0;
  Quantity filled = 0;
  Quantity remaining = 0;
  pb::OrderStatus status = pb::ORDER_STATUS_UNSPECIFIED;
  Sequence created_sequence = 0;
  Sequence updated_sequence = 0;
  std::int64_t created_at_ms = 0;
  std::int64_t expire_at_ms = 0;
  pb::RejectReason reject_reason = pb::REJECT_REASON_UNSPECIFIED;
  pb::CloseReason close_reason = pb::CLOSE_REASON_UNSPECIFIED;

  // Position inside its price level; meaningful only while resting.
  std::list<Order*>::iterator level_position{};
  bool resting = false;

  [[nodiscard]] bool open() const {
    return status == pb::ORDER_STATUS_ACCEPTED || status == pb::ORDER_STATUS_PARTIALLY_FILLED;
  }
};

// The complete order lifecycle. UNSPECIFIED means "does not exist yet".
[[nodiscard]] constexpr bool is_legal_transition(pb::OrderStatus from, pb::OrderStatus to) {
  switch (from) {
    case pb::ORDER_STATUS_UNSPECIFIED:
      return to == pb::ORDER_STATUS_ACCEPTED || to == pb::ORDER_STATUS_REJECTED;
    case pb::ORDER_STATUS_ACCEPTED:
    case pb::ORDER_STATUS_PARTIALLY_FILLED:
      return to == pb::ORDER_STATUS_PARTIALLY_FILLED || to == pb::ORDER_STATUS_FILLED ||
             to == pb::ORDER_STATUS_CANCELLED || to == pb::ORDER_STATUS_EXPIRED;
    default:
      return false;  // FILLED, CANCELLED, REJECTED and EXPIRED are terminal
  }
}

inline void to_proto(const Order& o, pb::Order* out) {
  out->set_order_id(o.id);
  out->set_account_id(o.account_id);
  out->set_instrument(o.instrument);
  out->set_client_order_id(o.client_order_id);
  out->set_side(o.side);
  out->set_type(o.type);
  out->set_time_in_force(o.tif);
  out->set_limit_price(o.limit_price);
  out->set_quantity(o.quantity);
  out->set_filled_quantity(o.filled);
  out->set_remaining_quantity(o.remaining);
  out->set_status(o.status);
  out->set_created_sequence(o.created_sequence);
  out->set_updated_sequence(o.updated_sequence);
  out->set_created_at_ms(o.created_at_ms);
  out->set_expire_at_ms(o.expire_at_ms);
  out->set_reject_reason(o.reject_reason);
  out->set_close_reason(o.close_reason);
}

[[nodiscard]] inline Order from_proto(const pb::Order& in) {
  Order o;
  o.id = in.order_id();
  o.account_id = in.account_id();
  o.instrument = in.instrument();
  o.client_order_id = in.client_order_id();
  o.side = in.side();
  o.type = in.type();
  o.tif = in.time_in_force();
  o.limit_price = in.limit_price();
  o.quantity = in.quantity();
  o.filled = in.filled_quantity();
  o.remaining = in.remaining_quantity();
  o.status = in.status();
  o.created_sequence = in.created_sequence();
  o.updated_sequence = in.updated_sequence();
  o.created_at_ms = in.created_at_ms();
  o.expire_at_ms = in.expire_at_ms();
  o.reject_reason = in.reject_reason();
  o.close_reason = in.close_reason();
  return o;
}

}  // namespace mp

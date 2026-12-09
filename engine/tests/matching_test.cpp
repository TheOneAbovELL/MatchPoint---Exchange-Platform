#include "harness.hpp"

namespace mp::test {
namespace {

using pb::SIDE_BUY;
using pb::SIDE_SELL;

class Matching : public ::testing::Test {
 protected:
  void SetUp() override { h.open({"alice", "bob", "carol"}); }
  Harness h;
};

TEST_F(Matching, OrderRestsOnAnEmptyBook) {
  const auto result = h.buy("alice", 10'000, 10);
  EXPECT_EQ(result.outcome.reject_reason(), pb::REJECT_REASON_UNSPECIFIED);
  EXPECT_EQ(result.outcome.order().status(), pb::ORDER_STATUS_ACCEPTED);
  EXPECT_EQ(result.outcome.fills_size(), 0);
  ASSERT_EQ(h.book().bids_size(), 1);
  EXPECT_EQ(h.book().bids(0).price(), 10'000);
  EXPECT_EQ(h.book().bids(0).quantity(), 10);
  EXPECT_EQ(h.book().asks_size(), 0);
}

TEST_F(Matching, ExactPriceFillsBothOrders) {
  const auto sell = h.sell("alice", 10'000, 10);
  const auto buy = h.buy("bob", 10'000, 10);
  EXPECT_EQ(buy.outcome.order().status(), pb::ORDER_STATUS_FILLED);
  ASSERT_EQ(buy.outcome.fills_size(), 1);
  EXPECT_EQ(buy.outcome.fills(0).price(), 10'000);
  EXPECT_EQ(buy.outcome.fills(0).quantity(), 10);
  EXPECT_EQ(h.engine().get_order("alice", sell.outcome.order().order_id()).status(),
            pb::ORDER_STATUS_FILLED);
  EXPECT_EQ(h.book().bids_size() + h.book().asks_size(), 0);
}

TEST_F(Matching, ExecutionUsesTheRestingPrice) {
  h.sell("alice", 9'900, 5);
  const auto buy = h.buy("bob", 10'100, 5);
  ASSERT_EQ(buy.outcome.fills_size(), 1);
  EXPECT_EQ(buy.outcome.fills(0).price(), 9'900);

  h.buy("alice", 10'100, 5);
  const auto sell = h.sell("bob", 9'900, 5);
  ASSERT_EQ(sell.outcome.fills_size(), 1);
  EXPECT_EQ(sell.outcome.fills(0).price(), 10'100);
}

TEST_F(Matching, PartialFillLeavesTheRemainderResting) {
  h.sell("alice", 10'000, 4);
  const auto buy = h.buy("bob", 10'000, 10);
  EXPECT_EQ(buy.outcome.order().status(), pb::ORDER_STATUS_PARTIALLY_FILLED);
  EXPECT_EQ(buy.outcome.order().filled_quantity(), 4);
  EXPECT_EQ(buy.outcome.order().remaining_quantity(), 6);
  ASSERT_EQ(h.book().bids_size(), 1);
  EXPECT_EQ(h.book().bids(0).quantity(), 6);
}

TEST_F(Matching, SweepsPriceLevelsBestFirst) {
  h.sell("alice", 10'200, 5);
  h.sell("alice", 10'000, 5);
  h.sell("carol", 10'100, 5);
  const auto buy = h.buy("bob", 10'150, 12);
  ASSERT_EQ(buy.outcome.fills_size(), 2);
  EXPECT_EQ(buy.outcome.fills(0).price(), 10'000);
  EXPECT_EQ(buy.outcome.fills(1).price(), 10'100);
  EXPECT_EQ(buy.outcome.order().remaining_quantity(), 2);
  EXPECT_EQ(h.book().bids(0).price(), 10'150);
  EXPECT_EQ(h.book().asks(0).price(), 10'200);
}

TEST_F(Matching, SellsSweepBidsHighestFirst) {
  h.buy("alice", 9'800, 5);
  h.buy("carol", 9'900, 5);
  const auto sell = h.sell("bob", 9'800, 10);
  ASSERT_EQ(sell.outcome.fills_size(), 2);
  EXPECT_EQ(sell.outcome.fills(0).price(), 9'900);
  EXPECT_EQ(sell.outcome.fills(1).price(), 9'800);
}

TEST_F(Matching, TimePriorityAtOnePrice) {
  const auto first = h.sell("alice", 10'000, 5);
  const auto second = h.sell("carol", 10'000, 5);
  h.buy("bob", 10'000, 7);
  const auto a = h.engine().get_order("alice", first.outcome.order().order_id());
  const auto c = h.engine().get_order("carol", second.outcome.order().order_id());
  EXPECT_EQ(a.status(), pb::ORDER_STATUS_FILLED);
  EXPECT_EQ(c.status(), pb::ORDER_STATUS_PARTIALLY_FILLED);
  EXPECT_EQ(c.filled_quantity(), 2);
}

TEST_F(Matching, PartiallyFilledOrderKeepsItsPriority) {
  const auto first = h.sell("alice", 10'000, 5);
  h.sell("carol", 10'000, 5);
  h.buy("bob", 10'000, 2);
  const auto next = h.buy("bob", 10'000, 2);
  ASSERT_EQ(next.outcome.fills_size(), 1);
  EXPECT_EQ(h.engine().get_order("alice", first.outcome.order().order_id()).filled_quantity(), 4);
}

TEST_F(Matching, CancelRemovesTheOrderFromTheMiddleOfALevel) {
  h.sell("alice", 10'000, 1);
  const auto middle = h.sell("carol", 10'000, 2);
  h.sell("alice", 10'000, 3);
  const auto cancel = h.cancel("carol", middle.outcome.order().order_id());
  EXPECT_EQ(cancel.outcome.order().status(), pb::ORDER_STATUS_CANCELLED);
  EXPECT_EQ(h.book().asks(0).quantity(), 4);
  const auto buy = h.buy("bob", 10'000, 10);
  EXPECT_EQ(buy.outcome.order().filled_quantity(), 4);
}

TEST_F(Matching, CancelledOrderNeverExecutes) {
  const auto sell = h.sell("alice", 10'000, 5);
  h.cancel("alice", sell.outcome.order().order_id());
  const auto buy = h.buy("bob", 10'000, 5);
  EXPECT_EQ(buy.outcome.fills_size(), 0);
}

TEST_F(Matching, CancelAfterPartialFillKeepsTheFill) {
  const auto sell = h.sell("alice", 10'000, 10);
  h.buy("bob", 10'000, 4);
  const auto cancel = h.cancel("alice", sell.outcome.order().order_id());
  EXPECT_EQ(cancel.outcome.order().filled_quantity(), 4);
  EXPECT_EQ(cancel.outcome.order().remaining_quantity(), 6);
  EXPECT_EQ(h.position("alice").reserved(), 0);
  EXPECT_EQ(h.position("alice").available(), 996);
}

TEST_F(Matching, CancelAfterFillIsRefused) {
  const auto sell = h.sell("alice", 10'000, 5);
  h.buy("bob", 10'000, 5);
  const auto cancel = h.cancel("alice", sell.outcome.order().order_id());
  EXPECT_EQ(cancel.outcome.reject_reason(), pb::REJECT_REASON_ORDER_NOT_CANCELLABLE);
}

TEST_F(Matching, CannotCancelTwiceOrCancelSomeoneElsesOrder) {
  const auto order = h.buy("alice", 10'000, 5);
  const auto id = order.outcome.order().order_id();
  EXPECT_EQ(h.cancel("bob", id).outcome.reject_reason(), pb::REJECT_REASON_ORDER_NOT_FOUND);
  EXPECT_EQ(h.cancel("alice", 9'999).outcome.reject_reason(), pb::REJECT_REASON_ORDER_NOT_FOUND);
  EXPECT_EQ(h.cancel("alice", id).outcome.reject_reason(), pb::REJECT_REASON_UNSPECIFIED);
  EXPECT_EQ(h.cancel("alice", id).outcome.reject_reason(), pb::REJECT_REASON_ORDER_NOT_CANCELLABLE);
  EXPECT_THROW(h.engine().get_order("bob", id), EngineError);
}

TEST_F(Matching, MarketOrderWithoutLiquidityIsRejected) {
  const auto result = h.market("bob", SIDE_BUY, 5);
  EXPECT_EQ(result.outcome.reject_reason(), pb::REJECT_REASON_NO_LIQUIDITY);
  EXPECT_EQ(result.outcome.order().status(), pb::ORDER_STATUS_REJECTED);
  EXPECT_EQ(h.account("bob").cash_reserved(), 0);
}

TEST_F(Matching, MarketOrderCancelsItsRemainder) {
  h.sell("alice", 10'000, 3);
  const auto result = h.market("bob", SIDE_BUY, 5);
  EXPECT_EQ(result.outcome.order().status(), pb::ORDER_STATUS_CANCELLED);
  EXPECT_EQ(result.outcome.order().close_reason(), pb::CLOSE_REASON_MARKET_REMAINDER);
  EXPECT_EQ(result.outcome.order().filled_quantity(), 3);
  EXPECT_EQ(h.book().bids_size(), 0);
  EXPECT_EQ(h.account("bob").cash_reserved(), 0);
}

TEST_F(Matching, MarketOrderStopsAtThePriceProtectionBound) {
  h.sell("alice", 10'000, 2);
  h.sell("alice", 10'500, 2);  // exactly 5% above the best price
  h.sell("alice", 10'501, 2);  // beyond it
  const auto result = h.market("bob", SIDE_BUY, 6);
  EXPECT_EQ(result.outcome.order().filled_quantity(), 4);
  EXPECT_EQ(result.outcome.order().limit_price(), 10'500);
  EXPECT_EQ(h.book().asks(0).price(), 10'501);
}

TEST_F(Matching, MarketSellRespectsTheLowerBound) {
  h.buy("alice", 10'000, 2);
  h.buy("alice", 9'499, 2);
  const auto result = h.market("bob", SIDE_SELL, 4);
  EXPECT_EQ(result.outcome.order().filled_quantity(), 2);
  EXPECT_EQ(result.outcome.order().limit_price(), 9'500);
}

TEST_F(Matching, ImmediateOrCancelNeverRests) {
  h.sell("alice", 10'000, 3);
  const auto result = h.buy("bob", 10'000, 10, pb::TIME_IN_FORCE_IOC);
  EXPECT_EQ(result.outcome.order().status(), pb::ORDER_STATUS_CANCELLED);
  EXPECT_EQ(result.outcome.order().close_reason(), pb::CLOSE_REASON_IOC_REMAINDER);
  EXPECT_EQ(result.outcome.order().filled_quantity(), 3);
  EXPECT_EQ(h.book().bids_size(), 0);
}

TEST_F(Matching, FillOrKillWithoutEnoughLiquidityDoesNothing) {
  h.sell("alice", 10'000, 3);
  h.sell("carol", 10'100, 3);
  const auto cash = h.account("bob").cash_available();
  const auto result = h.buy("bob", 10'000, 4, pb::TIME_IN_FORCE_FOK);
  EXPECT_EQ(result.outcome.reject_reason(), pb::REJECT_REASON_FOK_NOT_FILLABLE);
  EXPECT_EQ(result.outcome.fills_size(), 0);
  EXPECT_EQ(h.account("bob").cash_available(), cash);
  EXPECT_EQ(h.book().asks_size(), 2);
}

TEST_F(Matching, FillOrKillFillsAcrossLevels) {
  h.sell("alice", 10'000, 3);
  h.sell("carol", 10'100, 3);
  const auto result = h.buy("bob", 10'100, 6, pb::TIME_IN_FORCE_FOK);
  EXPECT_EQ(result.outcome.order().status(), pb::ORDER_STATUS_FILLED);
  EXPECT_EQ(result.outcome.fills_size(), 2);
}

TEST_F(Matching, SelfTradePreventionCancelsTheNewerOrder) {
  h.sell("carol", 9'900, 2);
  const auto own = h.sell("alice", 10'000, 5);
  const auto buy = h.buy("alice", 10'000, 6);
  EXPECT_EQ(buy.outcome.order().filled_quantity(), 2);  // carol's, ahead of her own
  EXPECT_EQ(buy.outcome.order().status(), pb::ORDER_STATUS_CANCELLED);
  EXPECT_EQ(buy.outcome.order().close_reason(), pb::CLOSE_REASON_SELF_TRADE_PREVENTION);
  EXPECT_EQ(h.engine().get_order("alice", own.outcome.order().order_id()).status(),
            pb::ORDER_STATUS_ACCEPTED);
}

TEST_F(Matching, FillOrKillDoesNotCountOwnOrders) {
  h.sell("alice", 10'000, 5);
  const auto result = h.buy("alice", 10'000, 5, pb::TIME_IN_FORCE_FOK);
  EXPECT_EQ(result.outcome.reject_reason(), pb::REJECT_REASON_FOK_NOT_FILLABLE);
}

TEST_F(Matching, InstrumentsAreIsolated) {
  h.limit("alice", SIDE_SELL, 10'000, 5);
  const auto other = h.limit("bob", SIDE_BUY, 25'000, 5, pb::TIME_IN_FORCE_GTC, "BETA");
  EXPECT_EQ(other.outcome.fills_size(), 0);
  EXPECT_EQ(h.book("ALPHA").asks_size(), 1);
  EXPECT_EQ(h.book("ALPHA").bids_size(), 0);
  EXPECT_EQ(h.book("BETA").bids_size(), 1);
}

TEST_F(Matching, RejectsInvalidInput) {
  const auto reason = [](const CommandResult& result) { return result.outcome.reject_reason(); };
  EXPECT_EQ(reason(h.limit("alice", SIDE_BUY, 10'000, 1, pb::TIME_IN_FORCE_GTC, "NOPE")),
            pb::REJECT_REASON_UNKNOWN_INSTRUMENT);
  EXPECT_EQ(reason(h.limit("alice", SIDE_BUY, 25'001, 1, pb::TIME_IN_FORCE_GTC, "BETA")),
            pb::REJECT_REASON_INVALID_TICK);
  EXPECT_EQ(reason(h.buy("alice", 0, 1)), pb::REJECT_REASON_INVALID_PRICE);
  EXPECT_EQ(reason(h.buy("alice", -5, 1)), pb::REJECT_REASON_INVALID_PRICE);
  EXPECT_EQ(reason(h.buy("alice", 10'000'001, 1)), pb::REJECT_REASON_INVALID_PRICE);
  EXPECT_EQ(reason(h.buy("alice", 10'000, 0)), pb::REJECT_REASON_INVALID_QUANTITY);
  EXPECT_EQ(reason(h.buy("alice", 10'000, -1)), pb::REJECT_REASON_INVALID_QUANTITY);
  EXPECT_EQ(reason(h.buy("alice", 10'000, 10'001)), pb::REJECT_REASON_MAX_ORDER_SIZE);
  EXPECT_EQ(reason(h.market("alice", SIDE_BUY, 1, pb::TIME_IN_FORCE_GTC)),
            pb::REJECT_REASON_INVALID_ORDER);
  EXPECT_EQ(reason(h.limit("alice", pb::SIDE_UNSPECIFIED, 10'000, 1)),
            pb::REJECT_REASON_INVALID_ORDER);
  EXPECT_EQ(h.book().bids_size(), 0);
  EXPECT_THROW(h.buy("nobody", 10'000, 1), EngineError);
  EXPECT_THROW(h.buy("SYSTEM", 10'000, 1), EngineError);
}

TEST_F(Matching, HaltedInstrumentRefusesNewOrdersButAllowsCancels) {
  const auto resting = h.buy("alice", 10'000, 1);
  h.engine().set_instrument_status("ALPHA", pb::INSTRUMENT_STATUS_HALTED);
  EXPECT_EQ(h.buy("bob", 10'000, 1).outcome.reject_reason(), pb::REJECT_REASON_INSTRUMENT_HALTED);
  EXPECT_EQ(h.cancel("alice", resting.outcome.order().order_id()).outcome.reject_reason(),
            pb::REJECT_REASON_UNSPECIFIED);
  h.engine().set_instrument_status("ALPHA", pb::INSTRUMENT_STATUS_ACTIVE);
  EXPECT_EQ(h.buy("bob", 10'000, 1).outcome.reject_reason(), pb::REJECT_REASON_UNSPECIFIED);
}

TEST_F(Matching, DuplicateClientOrderIdIsRejected) {
  SubmitCommand command;
  command.account_id = "alice";
  command.instrument = "ALPHA";
  command.side = SIDE_BUY;
  command.type = pb::ORDER_TYPE_LIMIT;
  command.limit_price = 10'000;
  command.quantity = 1;
  command.client_order_id = "mine-1";
  EXPECT_EQ(h.submit(command).outcome.reject_reason(), pb::REJECT_REASON_UNSPECIFIED);
  EXPECT_EQ(h.submit(command).outcome.reject_reason(), pb::REJECT_REASON_DUPLICATE_CLIENT_ORDER_ID);
  command.account_id = "bob";  // ids are scoped to the account
  EXPECT_EQ(h.submit(command).outcome.reject_reason(), pb::REJECT_REASON_UNSPECIFIED);
}

TEST_F(Matching, IdempotencyKeyReplaysTheOriginalResult) {
  h.sell("alice", 10'000, 10);
  SubmitCommand command;
  command.account_id = "bob";
  command.idempotency_key = "retry-me";
  command.instrument = "ALPHA";
  command.side = SIDE_BUY;
  command.type = pb::ORDER_TYPE_LIMIT;
  command.limit_price = 10'000;
  command.quantity = 4;
  const auto first = h.submit(command);
  const auto sequence = h.engine().last_sequence();
  const auto second = h.submit(command);
  EXPECT_FALSE(first.duplicate);
  EXPECT_TRUE(second.duplicate);
  EXPECT_EQ(first.outcome.SerializeAsString(), second.outcome.SerializeAsString());
  EXPECT_EQ(h.engine().last_sequence(), sequence);
  EXPECT_EQ(h.position("bob").available(), 1'004);

  command.quantity = 5;
  try {
    h.engine().submit(command);
    FAIL() << "a reused key with a different request must be refused";
  } catch (const EngineError& error) {
    EXPECT_EQ(error.code(), EngineError::Code::kConflict);
  }
}

TEST_F(Matching, RejectionsAreIdempotentToo) {
  SubmitCommand command;
  command.account_id = "bob";
  command.idempotency_key = "too-poor";
  command.instrument = "ALPHA";
  command.side = SIDE_BUY;
  command.type = pb::ORDER_TYPE_LIMIT;
  command.limit_price = 9'000'000;
  command.quantity = 100;
  EXPECT_EQ(h.submit(command).outcome.reject_reason(), pb::REJECT_REASON_INSUFFICIENT_FUNDS);
  h.engine().deposit({"bob", "top-up", kMaxDeposit});
  const auto again = h.submit(command);
  EXPECT_TRUE(again.duplicate);
  EXPECT_EQ(again.outcome.reject_reason(), pb::REJECT_REASON_INSUFFICIENT_FUNDS);
}

TEST_F(Matching, GoodTillDateExpiresAndReleases) {
  SubmitCommand command;
  command.account_id = "alice";
  command.instrument = "ALPHA";
  command.side = SIDE_BUY;
  command.type = pb::ORDER_TYPE_LIMIT;
  command.tif = pb::TIME_IN_FORCE_GTD;
  command.limit_price = 10'000;
  command.quantity = 3;
  command.expire_at_ms = h.now();
  EXPECT_EQ(h.submit(command).outcome.reject_reason(), pb::REJECT_REASON_INVALID_EXPIRY);

  command.expire_at_ms = h.now() + 1'000;
  const auto accepted = h.submit(command);
  EXPECT_EQ(h.account("alice").cash_reserved(), 30'000);
  EXPECT_EQ(h.engine().expire_due(), 0U);
  h.advance(1'000);
  EXPECT_EQ(h.engine().expire_due(), 1U);
  h.check();
  EXPECT_EQ(h.engine().get_order("alice", accepted.outcome.order().order_id()).status(),
            pb::ORDER_STATUS_EXPIRED);
  EXPECT_EQ(h.account("alice").cash_reserved(), 0);
}

TEST_F(Matching, ExpiredOrderIsNeverMatchedEvenBeforeTheTimerRuns) {
  SubmitCommand command;
  command.account_id = "alice";
  command.instrument = "ALPHA";
  command.side = SIDE_SELL;
  command.type = pb::ORDER_TYPE_LIMIT;
  command.tif = pb::TIME_IN_FORCE_GTD;
  command.limit_price = 10'000;
  command.quantity = 3;
  command.expire_at_ms = h.now() + 10;
  h.submit(command);
  h.advance(11);
  EXPECT_EQ(h.buy("bob", 10'000, 3).outcome.fills_size(), 0);
}

TEST(Lifecycle, TerminalStatesAllowNoTransition) {
  for (const auto from : {pb::ORDER_STATUS_FILLED, pb::ORDER_STATUS_CANCELLED,
                          pb::ORDER_STATUS_REJECTED, pb::ORDER_STATUS_EXPIRED}) {
    for (int to = pb::ORDER_STATUS_UNSPECIFIED; to <= pb::ORDER_STATUS_EXPIRED; ++to) {
      EXPECT_FALSE(is_legal_transition(from, static_cast<pb::OrderStatus>(to)));
    }
  }
  EXPECT_FALSE(is_legal_transition(pb::ORDER_STATUS_UNSPECIFIED, pb::ORDER_STATUS_FILLED));
  EXPECT_TRUE(is_legal_transition(pb::ORDER_STATUS_ACCEPTED, pb::ORDER_STATUS_FILLED));
}

TEST_F(Matching, BookDeltasAreContiguousPerInstrument) {
  h.sell("alice", 10'000, 5);
  h.limit("alice", SIDE_BUY, 24'000, 1, pb::TIME_IN_FORCE_GTC, "BETA");
  h.buy("bob", 10'000, 2);
  Sequence next = 1;
  std::map<std::string, Sequence> seen;
  for (const auto& payload : h.engine().read_batches(1, 1'000, 0, &next)) {
    pb::EventBatch batch;
    ASSERT_TRUE(batch.ParseFromString(payload));
    for (const auto& delta : batch.book_deltas()) {
      EXPECT_EQ(delta.book_sequence(), ++seen[delta.instrument()]);
    }
  }
  EXPECT_EQ(seen["ALPHA"], h.book("ALPHA").book_sequence());
  EXPECT_EQ(seen["BETA"], 1U);
  EXPECT_EQ(next, h.engine().last_sequence() + 1);
}

}  // namespace
}  // namespace mp::test

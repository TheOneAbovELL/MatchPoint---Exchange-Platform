#include "harness.hpp"

namespace mp {

// Reaches into State to damage it, proving reconciliation notices.
struct StateTestAccess {
  static Ledger& ledger(State& state) { return state.ledger_; }
  static Order& order(State& state, OrderId id) { return state.mutable_order(id); }
};

namespace test {
namespace {

constexpr Money kCash = 1'000'000'00;

class Accounting : public ::testing::Test {
 protected:
  void SetUp() override { h.open({"buyer", "seller"}); }
  Harness h;
};

TEST_F(Accounting, NewAccountReceivesTheGrant) {
  const auto account = h.account("buyer");
  EXPECT_EQ(account.cash_available(), kCash);
  EXPECT_EQ(account.cash_reserved(), 0);
  EXPECT_EQ(h.position("buyer").available(), 1'000);
  EXPECT_EQ(h.position("buyer").cost_basis(), 1'000 * 10'000);
}

TEST_F(Accounting, OpeningAnAccountTwiceGrantsOnce) {
  const auto sequence = h.engine().last_sequence();
  h.engine().open_account("buyer");
  EXPECT_EQ(h.engine().last_sequence(), sequence);
  EXPECT_EQ(h.account("buyer").cash_available(), kCash);
}

TEST_F(Accounting, BuyReservesAtTheLimitPrice) {
  h.buy("buyer", 10'000, 10);
  EXPECT_EQ(h.account("buyer").cash_reserved(), 100'000);
  EXPECT_EQ(h.account("buyer").cash_available(), kCash - 100'000);
}

TEST_F(Accounting, SellReservesInventory) {
  h.sell("seller", 10'000, 10);
  EXPECT_EQ(h.position("seller").reserved(), 10);
  EXPECT_EQ(h.position("seller").available(), 990);
}

TEST_F(Accounting, TradeSettlesBothSidesAndReleasesPriceImprovement) {
  h.sell("seller", 9'900, 10);
  h.buy("buyer", 10'100, 10);
  EXPECT_EQ(h.account("buyer").cash_available(), kCash - 99'000);
  EXPECT_EQ(h.account("buyer").cash_reserved(), 0);
  EXPECT_EQ(h.position("buyer").available(), 1'010);
  EXPECT_EQ(h.account("seller").cash_available(), kCash + 99'000);
  EXPECT_EQ(h.position("seller").available(), 990);
  EXPECT_EQ(h.position("seller").reserved(), 0);
}

TEST_F(Accounting, PartialFillConsumesOnlyTheFilledPart) {
  const auto buy = h.buy("buyer", 10'000, 10);
  h.sell("seller", 10'000, 4);
  EXPECT_EQ(h.account("buyer").cash_reserved(), 60'000);
  EXPECT_EQ(h.account("buyer").cash_available(), kCash - 100'000);
  h.cancel("buyer", buy.outcome.order().order_id());
  EXPECT_EQ(h.account("buyer").cash_reserved(), 0);
  EXPECT_EQ(h.account("buyer").cash_available(), kCash - 40'000);
}

TEST_F(Accounting, RejectedOrdersHaveNoFinancialEffect) {
  const auto before = h.account("buyer").SerializeAsString();
  EXPECT_EQ(h.buy("buyer", 10'000'000, 11).outcome.reject_reason(),
            pb::REJECT_REASON_INSUFFICIENT_FUNDS);
  EXPECT_EQ(h.sell("buyer", 10'000, 1'001).outcome.reject_reason(),
            pb::REJECT_REASON_INSUFFICIENT_INVENTORY);
  auto after = h.account("buyer");
  auto original = pb::AccountState();
  ASSERT_TRUE(original.ParseFromString(before));
  after.clear_sequence();
  original.clear_sequence();
  EXPECT_EQ(after.SerializeAsString(), original.SerializeAsString());
}

TEST_F(Accounting, TheSameResourcesCannotBackTwoOrders) {
  EXPECT_EQ(h.sell("seller", 20'000, 600).outcome.reject_reason(), pb::REJECT_REASON_UNSPECIFIED);
  EXPECT_EQ(h.sell("seller", 20'000, 600).outcome.reject_reason(),
            pb::REJECT_REASON_INSUFFICIENT_INVENTORY);
  // Below the asks, so these rest and keep their cash reserved.
  EXPECT_EQ(h.buy("buyer", 19'000, 5'000).outcome.reject_reason(), pb::REJECT_REASON_UNSPECIFIED);
  EXPECT_EQ(h.buy("buyer", 19'000, 300).outcome.reject_reason(),
            pb::REJECT_REASON_INSUFFICIENT_FUNDS);
}

TEST_F(Accounting, RealisedProfitUsesAverageCost) {
  // Seller's basis is 10,000 per unit; selling 10 at 12,000 earns 20,000.
  h.buy("buyer", 12'000, 10);
  h.sell("seller", 12'000, 10);
  EXPECT_EQ(h.position("seller").realized_pnl(), 20'000);
  EXPECT_EQ(h.position("seller").cost_basis(), 990 * 10'000);
  EXPECT_EQ(h.position("buyer").cost_basis(), 1'000 * 10'000 + 120'000);
  EXPECT_EQ(h.position("buyer").mark_price(), 12'000);
}

TEST_F(Accounting, SellingEverythingLeavesNoCostBasisResidue) {
  // Force an average cost that does not divide evenly, then liquidate in parts.
  h.sell("seller", 10'001, 7);
  h.buy("buyer", 10'001, 7);
  h.buy("seller", 10'003, 1'007);
  for (const Quantity part : {333, 333, 341}) h.sell("buyer", 10'003, part);
  EXPECT_EQ(h.position("buyer").available(), 0);
  EXPECT_EQ(h.position("buyer").cost_basis(), 0);
}

TEST_F(Accounting, DepositsAreCappedAndIdempotent) {
  EXPECT_EQ(h.engine().deposit({"buyer", "d1", 500}).outcome.reject_reason(),
            pb::REJECT_REASON_UNSPECIFIED);
  EXPECT_TRUE(h.engine().deposit({"buyer", "d1", 500}).duplicate);
  EXPECT_EQ(h.account("buyer").cash_available(), kCash + 500);
  for (const Money amount : {Money{0}, Money{-1}, kMaxDeposit + 1}) {
    EXPECT_EQ(h.engine().deposit({"buyer", h.next_key(), amount}).outcome.reject_reason(),
              pb::REJECT_REASON_DEPOSIT_LIMIT);
  }
  h.check();
}

TEST_F(Accounting, EveryEventBalancesPerAsset) {
  h.sell("seller", 9'900, 10);
  const auto buy = h.buy("buyer", 10'100, 25);
  h.cancel("buyer", buy.outcome.order().order_id());
  Sequence next = 1;
  std::map<std::pair<std::string, std::string>, std::pair<Money, Money>> rebuilt;
  for (const auto& payload : h.engine().read_batches(1, 10'000, 0, &next)) {
    pb::EventBatch batch;
    ASSERT_TRUE(batch.ParseFromString(payload));
    for (const auto& event : batch.events()) {
      std::map<std::string, Money> sums;
      for (const auto& posting : event.postings()) {
        sums[posting.asset()] += posting.amount();
        auto& balance = rebuilt[{posting.account_id(), posting.asset()}];
        (posting.bucket() == pb::BUCKET_AVAILABLE ? balance.first : balance.second) +=
            posting.amount();
      }
      for (const auto& [asset, sum] : sums) {
        EXPECT_EQ(sum, 0) << asset << " at " << event.sequence();
      }
    }
  }
  // The published postings alone reproduce the balances.
  for (const std::string id : {"buyer", "seller"}) {
    EXPECT_EQ((rebuilt[{id, kCashAsset}].first), h.account(id).cash_available());
    EXPECT_EQ((rebuilt[{id, kCashAsset}].second), h.account(id).cash_reserved());
    EXPECT_EQ((rebuilt[{id, "ALPHA"}].first), h.position(id).available());
  }
}

TEST_F(Accounting, ReconciliationDetectsInconsistencies) {
  const auto order = h.buy("buyer", 10'000, 10);
  const auto snapshot = h.engine().export_state();
  {
    State state = State::from_snapshot(snapshot);
    EXPECT_TRUE(state.check_invariants().empty());
    StateTestAccess::ledger(state).at("buyer").balances[kCashAsset].available += 1;
    EXPECT_FALSE(state.check_invariants().empty()) << "money created from nothing";
  }
  {
    State state = State::from_snapshot(snapshot);
    auto& cash = StateTestAccess::ledger(state).at("buyer").balances[kCashAsset];
    cash.reserved -= 1;
    cash.available += 1;
    EXPECT_FALSE(state.check_invariants().empty()) << "reservation no longer backs the order";
  }
  {
    State state = State::from_snapshot(snapshot);
    StateTestAccess::order(state, order.outcome.order().order_id()).filled += 1;
    EXPECT_FALSE(state.check_invariants().empty()) << "overfill";
  }
}

}  // namespace
}  // namespace test
}  // namespace mp

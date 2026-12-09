#include "mp/ledger/ledger.hpp"

#include <stdexcept>

namespace mp {

void Ledger::open(const std::string& account_id, const std::string& currency) {
  auto [it, inserted] = accounts_.try_emplace(account_id);
  if (!inserted) throw std::logic_error("ledger: account already open: " + account_id);
  it->second.currency = currency;
}

Account& Ledger::at(const std::string& account_id) {
  const auto it = accounts_.find(account_id);
  if (it == accounts_.end()) throw std::logic_error("ledger: unknown account: " + account_id);
  return it->second;
}

void Ledger::apply(const pb::Posting& posting, Sequence sequence) {
  Account& account = at(posting.account_id());
  Balance& balance = account.balances[posting.asset()];
  Money& bucket = posting.bucket() == pb::BUCKET_RESERVED ? balance.reserved : balance.available;
  bucket += posting.amount();
  account.updated_sequence = sequence;
  if (bucket < 0 && posting.account_id() != kSystemAccount) {
    throw std::logic_error("ledger: negative balance for " + posting.account_id() + " " +
                           posting.asset());
  }
}

}  // namespace mp

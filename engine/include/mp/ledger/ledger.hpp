#pragma once

#include <map>
#include <string>
#include <unordered_map>

#include "mp/domain/types.hpp"

namespace mp {

struct Balance {
  Money available = 0;
  Money reserved = 0;
};

// Cost accounting for one instrument. Quantity is not stored here: it is the
// inventory balance (available + reserved), so there is one source for it.
struct Position {
  Money cost_basis = 0;
  Money realized_pnl = 0;
};

struct Account {
  std::string currency;
  std::map<std::string, Balance> balances;  // asset -> balance
  std::map<std::string, Position> positions;
  Sequence updated_sequence = 0;

  [[nodiscard]] Balance balance(const std::string& asset) const {
    const auto it = balances.find(asset);
    return it == balances.end() ? Balance{} : it->second;
  }
  [[nodiscard]] Position position(const std::string& instrument) const {
    const auto it = positions.find(instrument);
    return it == positions.end() ? Position{} : it->second;
  }
};

// Balances change only through apply(), which takes double-entry postings.
class Ledger {
 public:
  void open(const std::string& account_id, const std::string& currency);
  [[nodiscard]] bool has(const std::string& account_id) const {
    return accounts_.contains(account_id);
  }
  [[nodiscard]] const Account* find(const std::string& account_id) const {
    const auto it = accounts_.find(account_id);
    return it == accounts_.end() ? nullptr : &it->second;
  }
  [[nodiscard]] Account& at(const std::string& account_id);

  void apply(const pb::Posting& posting, Sequence sequence);

  [[nodiscard]] const std::unordered_map<std::string, Account>& accounts() const {
    return accounts_;
  }

 private:
  std::unordered_map<std::string, Account> accounts_;
};

}  // namespace mp

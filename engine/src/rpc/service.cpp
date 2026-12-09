#include "mp/rpc/service.hpp"

#include <cstring>

#include "mp/util/log.hpp"

namespace mp::rpc {
namespace {

// Compares in time independent of where the first difference is.
bool constant_time_equal(const std::string& expected, const grpc::string_ref& actual) {
  unsigned char difference = expected.size() == actual.size() ? 0 : 1;
  for (std::size_t i = 0; i < actual.size(); ++i) {
    difference |= static_cast<unsigned char>(actual.data()[i]) ^
                  static_cast<unsigned char>(expected.empty() ? 0 : expected[i % expected.size()]);
  }
  return difference == 0;
}

grpc::StatusCode status_code(EngineError::Code code) {
  switch (code) {
    case EngineError::Code::kInvalidArgument:
      return grpc::StatusCode::INVALID_ARGUMENT;
    case EngineError::Code::kNotFound:
      return grpc::StatusCode::NOT_FOUND;
    case EngineError::Code::kConflict:
      return grpc::StatusCode::ALREADY_EXISTS;
    case EngineError::Code::kUnavailable:
      return grpc::StatusCode::UNAVAILABLE;
  }
  return grpc::StatusCode::INTERNAL;
}

}  // namespace

bool Service::authorised(const grpc::ServerContext& context) const {
  if (token_.empty()) return true;  // only reachable with the explicit insecure flag
  const auto& metadata = context.client_metadata();
  const auto it = metadata.find(kTokenHeader);
  return it != metadata.end() && constant_time_equal(token_, it->second);
}

template <typename Handler>
grpc::Status Service::handle(grpc::ServerContext* context, Handler&& handler) const {
  if (!authorised(*context)) {
    return {grpc::StatusCode::UNAUTHENTICATED, "missing or wrong engine token"};
  }
  try {
    handler();
    return grpc::Status::OK;
  } catch (const EngineError& error) {
    return {status_code(error.code()), error.what()};
  } catch (const std::exception& error) {
    log::error("unhandled error", {{"reason", std::string(error.what())}});
    return {grpc::StatusCode::INTERNAL, "internal engine error"};
  }
}

void Service::log_command(const char* command, const std::string& request_id,
                          const pb::CommandResponse& response) const {
  if (!log_commands_) return;
  const auto& outcome = response.outcome();
  log::info("command", {{"command", command},
                        {"request_id", request_id},
                        {"sequence", static_cast<std::uint64_t>(outcome.sequence())},
                        {"order_id", static_cast<std::uint64_t>(outcome.order().order_id())},
                        {"status", pb::OrderStatus_Name(outcome.order().status())},
                        {"reject", pb::RejectReason_Name(outcome.reject_reason())},
                        {"fills", outcome.fills_size()},
                        {"duplicate", response.duplicate() ? 1 : 0}});
}

grpc::Status Service::OpenAccount(grpc::ServerContext* context,
                                  const pb::OpenAccountRequest* request,
                                  pb::AccountState* response) {
  return handle(context, [&] { *response = engine_.open_account(request->account_id()); });
}

grpc::Status Service::Deposit(grpc::ServerContext* context, const pb::DepositRequest* request,
                              pb::CommandResponse* response) {
  return handle(context, [&] {
    const auto result =
        engine_.deposit({request->account_id(), request->idempotency_key(), request->amount()});
    *response->mutable_outcome() = result.outcome;
    response->set_duplicate(result.duplicate);
    log_command("deposit", request->request_id(), *response);
  });
}

grpc::Status Service::SubmitOrder(grpc::ServerContext* context,
                                  const pb::SubmitOrderRequest* request,
                                  pb::CommandResponse* response) {
  return handle(context, [&] {
    SubmitCommand command;
    command.account_id = request->account_id();
    command.idempotency_key = request->idempotency_key();
    command.client_order_id = request->client_order_id();
    command.instrument = request->instrument();
    command.side = request->side();
    command.type = request->type();
    command.tif = request->time_in_force();
    command.limit_price = request->limit_price();
    command.quantity = request->quantity();
    command.expire_at_ms = request->expire_at_ms();
    const auto result = engine_.submit(command);
    *response->mutable_outcome() = result.outcome;
    response->set_duplicate(result.duplicate);
    log_command("submit", request->request_id(), *response);
  });
}

grpc::Status Service::CancelOrder(grpc::ServerContext* context,
                                  const pb::CancelOrderRequest* request,
                                  pb::CommandResponse* response) {
  return handle(context, [&] {
    const auto result =
        engine_.cancel({request->account_id(), request->idempotency_key(), request->order_id()});
    *response->mutable_outcome() = result.outcome;
    response->set_duplicate(result.duplicate);
    log_command("cancel", request->request_id(), *response);
  });
}

grpc::Status Service::GetOrder(grpc::ServerContext* context, const pb::GetOrderRequest* request,
                               pb::Order* response) {
  return handle(context,
                [&] { *response = engine_.get_order(request->account_id(), request->order_id()); });
}

grpc::Status Service::ListOpenOrders(grpc::ServerContext* context,
                                     const pb::ListOpenOrdersRequest* request,
                                     pb::ListOpenOrdersResponse* response) {
  return handle(context, [&] { *response = engine_.list_open_orders(request->account_id()); });
}

grpc::Status Service::GetOrderBookSnapshot(grpc::ServerContext* context,
                                           const pb::OrderBookRequest* request,
                                           pb::OrderBookSnapshot* response) {
  return handle(context,
                [&] { *response = engine_.order_book(request->instrument(), request->depth()); });
}

grpc::Status Service::GetAccountState(grpc::ServerContext* context,
                                      const pb::GetAccountStateRequest* request,
                                      pb::AccountState* response) {
  return handle(context, [&] { *response = engine_.account_state(request->account_id()); });
}

grpc::Status Service::ListInstruments(grpc::ServerContext* context,
                                      const pb::ListInstrumentsRequest*,
                                      pb::ListInstrumentsResponse* response) {
  return handle(context, [&] { *response = engine_.list_instruments(); });
}

grpc::Status Service::SetInstrumentStatus(grpc::ServerContext* context,
                                          const pb::SetInstrumentStatusRequest* request,
                                          pb::Instrument* response) {
  return handle(context, [&] {
    *response = engine_.set_instrument_status(request->instrument(), request->status());
    log::info("instrument status changed",
              {{"request_id", request->request_id()},
               {"instrument", request->instrument()},
               {"status", pb::InstrumentStatus_Name(request->status())}});
  });
}

grpc::Status Service::GetEngineStatus(grpc::ServerContext* context, const pb::EngineStatusRequest*,
                                      pb::EngineStatus* response) {
  return handle(context, [&] { *response = engine_.status(); });
}

grpc::Status Service::Reconcile(grpc::ServerContext* context, const pb::ReconcileRequest*,
                                pb::ReconcileResponse* response) {
  return handle(context, [&] { *response = engine_.reconcile(); });
}

grpc::Status Service::TakeSnapshot(grpc::ServerContext* context, const pb::TakeSnapshotRequest*,
                                   pb::TakeSnapshotResponse* response) {
  return handle(context, [&] { response->set_sequence(engine_.take_snapshot()); });
}

grpc::Status Service::SubscribeEvents(grpc::ServerContext* context,
                                      const pb::SubscribeEventsRequest* request,
                                      grpc::ServerWriter<pb::EventBatch>* writer) {
  return handle(context, [&] {
    Sequence next = request->from_sequence() == 0 ? 1 : request->from_sequence();
    while (!stopping_ && !context->IsCancelled()) {
      for (const std::string& payload : engine_.read_batches(next, 64, 250, &next)) {
        pb::EventBatch batch;
        if (!batch.ParseFromString(payload)) {
          throw EngineError(EngineError::Code::kUnavailable, "undecodable log record");
        }
        if (!writer->Write(batch)) return;
      }
    }
  });
}

}  // namespace mp::rpc

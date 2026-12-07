from can.v1 import can_pb2, can_pb2_grpc as db

subs = [422,678,550]
def run():
    channel = db.insecure_channel("localhost:50051")
    stub = db.CanBridgeStub(channel)

    # Response-streaming RPC
    for mess in stub.SubscribeTo()

if __name__ == "__main__":
    run()
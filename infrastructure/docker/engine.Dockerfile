FROM ubuntu:26.04 AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates g++ cmake ninja-build \
      libgrpc++-dev libprotobuf-dev protobuf-compiler protobuf-compiler-grpc \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY proto proto
COPY engine engine
RUN cmake -S engine -B /build -G Ninja -DCMAKE_BUILD_TYPE=Release \
      -DMP_BUILD_TESTS=OFF -DMP_BUILD_BENCHMARKS=OFF \
    && cmake --build /build \
    && strip /build/matchpoint-engine /build/matchpoint-walctl
# Collect exactly the shared libraries the binaries need.
RUN mkdir -p /out/lib /out/bin \
    && cp /build/matchpoint-engine /build/matchpoint-walctl /out/bin/ \
    && ldd /out/bin/matchpoint-engine /out/bin/matchpoint-walctl \
       | awk '/=> \//{print $3}' | sort -u \
       | grep -vE '/(libc|libm|libpthread|libdl|librt|libgcc_s|libstdc\+\+)\.so' \
       | xargs -I{} cp -L {} /out/lib/

FROM ubuntu:26.04
COPY --from=build /out/lib/ /usr/local/lib/matchpoint/
COPY --from=build /out/bin/ /usr/local/bin/
RUN echo /usr/local/lib/matchpoint > /etc/ld.so.conf.d/matchpoint.conf && ldconfig \
    && useradd --system --uid 10001 --no-create-home matchpoint \
    && mkdir -p /var/lib/matchpoint && chown matchpoint /var/lib/matchpoint && chmod 700 /var/lib/matchpoint
USER 10001
VOLUME /var/lib/matchpoint
ENTRYPOINT ["matchpoint-engine"]

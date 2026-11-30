# Build from the repository root: docker build -f examples/pet-backend-typescript/Dockerfile .
FROM node:22-slim
WORKDIR /app
COPY examples/signing/typescript/sigverify.ts /app/sigverify.ts
COPY examples/pet-backend-typescript/server.ts /app/server.ts
USER node
EXPOSE 9090
ENTRYPOINT ["node", "--experimental-strip-types", "--no-warnings", "/app/server.ts"]

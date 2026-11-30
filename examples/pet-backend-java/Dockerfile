# Build from the repository root: docker build -f examples/pet-backend-java/Dockerfile .
FROM eclipse-temurin:21-jdk AS build
WORKDIR /src
COPY examples/signing/java/SigVerify.java examples/pet-backend-java/PetShop.java ./
RUN javac -d /out SigVerify.java PetShop.java

FROM eclipse-temurin:21-jre
COPY --from=build /out /app
USER nobody
EXPOSE 9090
ENTRYPOINT ["java", "-cp", "/app", "PetShop"]

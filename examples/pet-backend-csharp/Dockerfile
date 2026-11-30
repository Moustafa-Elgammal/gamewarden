# Build from the repository root: docker build -f examples/pet-backend-csharp/Dockerfile .
FROM mcr.microsoft.com/dotnet/sdk:8.0 AS build
ENV DOTNET_NOLOGO=1 DOTNET_CLI_TELEMETRY_OPTOUT=1
WORKDIR /src
COPY examples/signing/csharp/SigVerify.cs examples/pet-backend-csharp/PetShop.csproj examples/pet-backend-csharp/Program.cs ./
RUN dotnet publish PetShop.csproj -c Release -o /out

FROM mcr.microsoft.com/dotnet/aspnet:8.0
COPY --from=build /out /app
USER app
EXPOSE 9090
ENTRYPOINT ["dotnet", "/app/PetShop.dll"]

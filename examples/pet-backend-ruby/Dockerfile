# Build from the repository root: docker build -f examples/pet-backend-ruby/Dockerfile .
FROM ruby:3.4-slim
WORKDIR /app
# Install exactly the gems in Gemfile.lock (WEBrick only), and fail if the lockfile is stale.
ENV BUNDLE_DEPLOYMENT=true
COPY examples/pet-backend-ruby/Gemfile examples/pet-backend-ruby/Gemfile.lock /app/
RUN bundle install
COPY examples/signing/ruby/sigverify.rb /app/sigverify.rb
COPY examples/pet-backend-ruby/server.rb /app/server.rb
USER nobody
ENV HOME=/tmp
EXPOSE 9090
ENTRYPOINT ["ruby", "/app/server.rb"]

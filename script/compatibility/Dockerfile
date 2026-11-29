FROM ruby:4.0.0-bookworm@sha256:aab0485ad041119191cb687f720bfe8b8963712fd2f9fc950732ee5b34576bb8
COPY packages/ /tmp/packages/
RUN gem install --local --no-document --ignore-dependencies /tmp/packages/*.gem && rm -rf /tmp/packages
COPY seed.gem /tmp/seed.gem
RUN gem install --local --no-document /tmp/seed.gem && \
    cp "$(gem environment gemdir)"/gems/concurrent-ruby-*/lib/concurrent-ruby/concurrent/concurrent_ruby.jar /opt/concurrent_ruby.jar && \
    rm /tmp/seed.gem

FROM ruby:3.2.5-bookworm@sha256:681581ccc6d980e05ec4643a9ab209a5e31394950d63aa52a2d12a0c9e28fa1c
COPY packages/ /tmp/packages/
RUN gem install --local --no-document --ignore-dependencies /tmp/packages/*.gem && rm -rf /tmp/packages
COPY seed.gem /tmp/seed.gem
RUN gem install --local --no-document /tmp/seed.gem && \
    cp "$(gem environment gemdir)"/gems/concurrent-ruby-*/lib/concurrent-ruby/concurrent/concurrent_ruby.jar /opt/concurrent_ruby.jar && \
    rm /tmp/seed.gem

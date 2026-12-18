# Run from the repository root with bundle exec ruby test/deployment/secrets.rb.
require "kamal"
require "open3"
require "tmpdir"
require "fileutils"
require "socket"
require "tempfile"

root = Dir.pwd
ENV["PATH"] = "#{root}/test/deployment/fixtures:#{ENV.fetch("PATH")}"
ENV["FIXTURE_SUFFIX"] = %q{ $NAME ${NAME} $$NAME ' " \path \$NAME $(literal)}
ENV["NAME"] = "expanded"
keys = %w[SECRET_KEY_BASE POSTGRES_PASSWORD ACTIVE_RECORD_ENCRYPTION_PRIMARY_KEY
  ACTIVE_RECORD_ENCRYPTION_DETERMINISTIC_KEY ACTIVE_RECORD_ENCRYPTION_KEY_DERIVATION_SALT
  GITHUB_CLIENT_SECRET GITHUB_WEBHOOK_SECRET GITHUB_PRIVATE_KEY_BASE64 APPSIGNAL_PUSH_API_KEY
  APPSIGNAL_FRONTEND_API_KEY RESEND_API_KEY SIGNUP_NOTIFY_EMAIL]
config = Kamal::Configuration.create_from(config_file: Pathname("config/deploy.yml"))
web = config.role("web").env(config.primary_host)
abort "Unexpected signup notification sender" unless web.clear.fetch("SIGNUP_NOTIFY_FROM") == "Commitkin <notifications@updates.commitkin.com>"
abort "Expected a public PostHog project token" unless /\Aphc_[a-zA-Z0-9]+\z/.match?(web.clear.fetch("POSTHOG_PROJECT_TOKEN"))
{ web => keys, config.accessory("db").env => %w[POSTGRES_PASSWORD] }.each do |service, expected|
  abort "Unexpected secret membership" unless service.secret_keys.sort == expected.sort
  Tempfile.create("commitkin-synthetic") do |file|
    file.write(service.secrets_io.read)
    file.flush
    output, status = Open3.capture2("docker", "run", "--rm", "--network", "none", "--env-file", file.path,
      "postgres:18", "printenv", *expected)
    abort "Container secret bytes differ" unless status.success? &&
      output == expected.map { |name| "#{name}#{ENV.fetch("FIXTURE_SUFFIX")}\n" }.join
  end
end

# Exercise the stock CLI against a loopback SSH listener. Even a broken hook cannot reach production.
Dir.mktmpdir do |dir|
  FileUtils.cp_r(".kamal", dir)
  FileUtils.mkdir_p("#{dir}/config")
  TCPServer.open("127.0.0.1", 0) do |server|
    deploy = File.read("config/deploy.yml").sub(config.primary_host, "127.0.0.1")
    File.write("#{dir}/config/deploy.yml", deploy + "\nssh:\n  port: #{server.addr[1]}\n")
    %w[MISSING_SECRET BLANK_SECRET].each do |failure|
      reader = Thread.new do
        client = server.accept
        client.close
        true
      end
      begin
        output, status = Open3.capture2e({ failure => "POSTGRES_PASSWORD", "VERSION" => "fixture",
          "BUNDLE_GEMFILE" => "#{root}/Gemfile" }, "#{root}/bin/kamal", "app", "details", chdir: dir)
        abort "Expected local pre-connect rejection" unless !status.success? &&
          output.include?("Missing deployment secret POSTGRES_PASSWORD") && reader.alive?
      ensure
        reader.kill.join
      end
    end
  end
end
puts "Container membership, literal bytes, and pre-connect checks passed"

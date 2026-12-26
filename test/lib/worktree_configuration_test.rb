require "test_helper"

class WorktreeConfigurationTest < ActiveSupport::TestCase
  test "cleanup covers all development database roles" do
    roles = ActiveRecord::Base.configurations.configs_for(env_name: "development", include_hidden: true).map(&:name)

    assert_predicate Railtree.config.database, :prune?
    assert_predicate Railtree.config.database, :fresh?
    assert_empty Railtree.config.database.external
    assert_equal %w[cable primary queue], roles.sort
  end

  test "job queues use the test checkout namespace" do
    assert_equal "#{Railtree.resource_namespace}_default", ApplicationJob.new.queue_name
    assert_equal ApplicationJob.new.queue_name, Railtree.queue_name(:default)
  end

  test "both launchers send Rails directly to Portless and bin/dev forwards arguments" do
    Dir.mktmpdir do |directory|
      executable = File.join(directory, "portless")
      File.write(executable, "#!#{RbConfig.ruby}\nputs ARGV\n")
      FileUtils.chmod(0o755, executable)
      environment = { "PATH" => "#{directory}:#{ENV.fetch("PATH")}", "RAILS_ENV" => "development" }
      command = [ Railtree.service_name, "bin/rails", "server" ]
      arguments = [ "--binding", "127.0.0.1", "--pid", "tmp/server with spaces.pid" ]

      { [ "bin/dev", *arguments ] => command + arguments, [ "bin/worktree", "server" ] => command }.each do |launcher, expected|
        output = IO.popen([ environment, *launcher ], chdir: Rails.root, &:read)
        assert_predicate $?, :success?, output
        assert_equal expected, output.lines(chomp: true)
      end

      %w[--port=4100 --environment=production].each do |option|
        output = IO.popen([ environment, "bin/dev", option ], chdir: Rails.root, err: [ :child, :out ], &:read)
        assert_not_predicate $?, :success?, output
        assert_includes output, option.split("=").first
      end
    end
  end
end

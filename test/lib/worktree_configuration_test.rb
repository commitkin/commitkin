require "test_helper"

class WorktreeConfigurationTest < ActiveSupport::TestCase
  test "new worktrees clone only the development primary and track every role for cleanup" do
    roles = ActiveRecord::Base.configurations.configs_for(env_name: "development", include_hidden: true).map(&:name)

    assert_equal [ "primary" ], Railtree.config.clone_databases
    assert_predicate Railtree.config, :prune?
    assert_equal (roles - [ "primary" ]).sort, Railtree.config.databases.sort
  end

  test "both launchers send Rails directly to Portless and bin/dev forwards arguments" do
    Dir.mktmpdir do |directory|
      executable = File.join(directory, "portless")
      File.write(executable, "#!#{RbConfig.ruby}\nputs ARGV\n")
      FileUtils.chmod(0o755, executable)
      environment = { "PATH" => "#{directory}:#{ENV.fetch("PATH")}" }
      command = [ Railtree.service_name, "bin/rails", "server" ]
      arguments = [ "--binding", "127.0.0.1", "--pid", "tmp/server with spaces.pid" ]

      { [ "bin/dev", *arguments ] => command + arguments, [ "bin/worktree", "--server" ] => command }.each do |launcher, expected|
        output = IO.popen([ environment, *launcher ], chdir: Rails.root, &:read)
        assert_predicate $?, :success?, output
        assert_equal expected, output.lines(chomp: true)
      end
    end
  end
end

require "test_helper"
require "kamal"
require "open3"

class DeploymentPruneTest < ActiveSupport::TestCase
  test "removes only stale tags, skipping digest-only entries even from another registry" do
    output, error, status = prune

    assert_predicate status, :success?, error
    assert_equal [ "localhost:5555/commitkin:stale", "localhost:5555/commitkin:older" ], output.lines(chomp: true)
  end

  test "fails closed when Docker cannot list images or retained containers" do
    %w[image container].each do |failure|
      output, error, status = prune(failure)

      refute_predicate status, :success?
      assert_includes error, "Docker #{failure} failed"
      assert_empty output
    end
  end

  test "a failed removal stops pruning before another tag can mask it" do
    output, error, status = prune("rmi")

    refute_predicate status, :success?
    assert_includes error, "Docker rmi failed"
    assert_equal "localhost:5555/commitkin:stale\n", output
  end

  private
    def prune(failure = nil)
      config = Kamal::Configuration.create_from(config_file: Rails.root.join("config/deploy.yml"))
      command = Kamal::Commands::Prune.new(config).tagged_images
      env = { "PATH" => "#{__dir__}/prune:/usr/bin:/bin", "DOCKER_HOST" => "unix:///nonexistent/docker.sock", "FAIL" => failure.to_s }
      Open3.capture3(env, "/bin/sh", "-c", SSHKit::Command.new(*command).to_command)
    end
end

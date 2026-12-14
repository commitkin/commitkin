require "test_helper"
require "puma"
require "puma/configuration"

class PumaConfigurationTest < ActiveSupport::TestCase
  test "linked development previews start workers only on request" do
    worktree = RailsWorktree::GitWorktree.new(Rails.root)
    refute_includes plugins("development", worktree:), :solid_queue
    refute_includes plugins("development", worktree:, flag: "0"), :solid_queue
    assert_includes plugins("development", worktree:, flag: "1"), :solid_queue
  end

  test "the main checkout starts workers automatically and production follows the deployment flag" do
    assert_includes plugins("development"), :solid_queue
    refute_includes plugins("production"), :solid_queue
    assert_includes plugins("production", flag: "true"), :solid_queue
  end

  private
    def plugins(environment, worktree: nil, flag: nil)
      previous = ENV["SOLID_QUEUE_IN_PUMA"]
      ENV["SOLID_QUEUE_IN_PUMA"] = flag
      loaded = []
      config = Puma::Configuration.new(config_files: [ Rails.root.join("config/puma.rb").to_s ])
      Rails.stub(:env, ActiveSupport::EnvironmentInquirer.new(environment)) do
        RailsWorktree.stub(:current, worktree) do
          config.stub(:load_plugin, ->(name) { loaded << name }) { config.load }
        end
      end
      loaded
    ensure
      ENV["SOLID_QUEUE_IN_PUMA"] = previous
    end
end

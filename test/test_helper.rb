ENV["RAILS_ENV"] ||= "test"
require_relative "../config/environment"
require "rails/test_help"
require_relative "test_helpers/session_test_helper"
require_relative "test_helpers/webmock_stubs"

require "minitest/mock"
require "active_support/testing/method_call_assertions"
require "webmock/minitest"
require "turbo/broadcastable/test_helper"

WebMock.disable_net_connect!(allow_localhost: true)

module ActiveSupport
  class TestCase
    include ActiveJob::TestHelper
    include ActionMailer::TestHelper
    include Turbo::Broadcastable::TestHelper
    include FactoryBot::Syntax::Methods
    include WebMockStubs
    include ActiveSupport::Testing::MethodCallAssertions

    max_workers = 8 # fastest on my machine
    workers =
      if (Concurrent.available_processor_count || Concurrent.processor_count).floor < max_workers || ENV["CI"].present?
        :number_of_processors
      else
        max_workers
      end
    parallelize workers: workers

    # Setup all fixtures in test/fixtures/*.yml for all tests in alphabetical order.
    fixtures :all

    # Add more helper methods to be used by all tests here...

    def sawyer_resource(payload)
      Sawyer::Resource.new(Sawyer::Agent.new("https://api.github.com"), payload)
    end
  end
end

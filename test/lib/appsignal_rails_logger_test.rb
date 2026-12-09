require "test_helper"

class AppsignalRailsLoggerTest < ActiveSupport::TestCase
  test "silenced requests cannot forward their receipt URL through tagged broadcast logging" do
    logger = ActiveSupport::TaggedLogging.new(ActiveSupport::BroadcastLogger.new(AppsignalRailsLogger.new("rails")))
    sent = []
    emit = ->(_group, _severity, _format, message, _attributes) { sent << message }
    Appsignal::Backends.logger.stub(:emit, emit) do
      logger.silence { logger.info("GET /erasures/private-signed-receipt") }
      logger.info("request finished")
    end

    assert_equal [ "request finished" ], sent.map(&:chomp)
  end
end

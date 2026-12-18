require "test_helper"

class SignupNotificationJobTest < ActiveJob::TestCase
  test "delivers the signup notification" do
    user = users(:one)
    assert_called(user, :deliver_signup_notification) { SignupNotificationJob.perform_now(user) }
  end

  test "reports a rejected enqueue" do
    SignupNotificationJob.stub(:perform_later, false) do
      assert_error_reported(ActiveJob::EnqueueError) { SignupNotificationJob.enqueue_after_commit(users(:one)) }
    end
  end

  test "discards the notification if the user was deleted before delivery" do
    user = create(:user)
    SignupNotificationJob.perform_later(user)
    user.destroy!
    assert_not_called_on_instance_of(User, :deliver_signup_notification) { perform_enqueued_jobs }
  end

  test "retries a transient failure with the same signup key and message" do
    user = users(:one)
    settings = ActiveSupport::OrderedOptions.new
    settings.recipient = "owner@example.org"
    settings.sender = "notify@example.org"
    settings.api_key = "test-key"
    requests = []
    stub_request(:post, "https://api.resend.com/emails").with { |request|
      requests << [ request.headers.fetch("Idempotency-Key"), request.body ]
    }.to_return(status: 503).then.to_return_json(body: { id: SecureRandom.uuid })

    Rails.configuration.x.stub(:signup_notifications, -> { settings }) do
      assert_enqueued_with(job: SignupNotificationJob, args: [ user ]) { SignupNotificationJob.perform_now(user) }
      perform_enqueued_jobs
    end
    assert_equal 2, requests.size
    assert_equal "signup/#{user.id}", requests.first.first
    assert_equal requests.first, requests.last
  end

  test "permanent provider failures surface without retry" do
    user = users(:one)
    user.stub(:deliver_signup_notification, -> { raise Faraday::ForbiddenError }) do
      assert_raises(Faraday::ForbiddenError) { SignupNotificationJob.perform_now(user) }
    end
    assert_no_enqueued_jobs
  end
end

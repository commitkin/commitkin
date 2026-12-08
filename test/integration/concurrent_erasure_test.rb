require "test_helper"
require "timeout"

class ConcurrentErasureTest < ActionDispatch::IntegrationTest
  self.use_transactional_tests = false

  setup do
    @user = create(:user)
    @installation = personal_installation(@user)
    @deliveries = []
  end

  teardown do
    @deliveries.each(&:delete)
    Erasure.where(owner_key: Erasure.key(:owner, @user.github_id)).delete_all
    GitHubAccount.find_by(id: @installation.account_id)&.destroy!
    User.find_by(id: @user.id)&.destroy!
  end

  test "personal deletion clears an installation event waiting to be processed" do
    pending = installation_event("suspend")
    overlap(waiting: -> { GitHub::WebhookJob.new.perform(pending) }) do
      Erasure.remove!(owner_id: @user.github_id, installation_number: @installation.github_id, user: @user)
    end

    assert_empty pending.reload.payload
    assert_predicate pending, :processed?
    assert_not GitHubAccount.exists?(@installation.account_id)
    assert_not User.exists?(@user.id)
  end

  test "an uninstall clears another delivery for the same installation" do
    uninstall = installation_event("deleted", include_account: false)
    pending = installation_event("created")
    overlap(waiting: -> { GitHub::WebhookJob.new.perform(pending) }) do
      GitHub::WebhookJob.new.perform(uninstall)
    end

    @deliveries.each do |delivery|
      assert_empty delivery.reload.payload
      assert_predicate delivery, :processed?
    end
    assert_not GitHubAccount.exists?(@installation.account_id)
    assert User.exists?(@user.id)
  end

  test "two verified browsers deleting the same account get one receipt and both sign out" do
    first, second = Array.new(2) do
      open_session do |browser|
        browser.sign_in_as(@user)
        Current.session.update!(erasure_verified_at: Time.current)
      end
    end
    Current.reset
    stub_request(:get, "https://api.github.com/users/#{@user.login}/installation")
      .to_return_json(body: { id: @installation.github_id, account: { id: @user.github_id, type: "User" } })
    params = { scope: "personal", target: @installation.signed_id(purpose: :erase_installation) }
    overlap(waiting: -> { second.post erasures_path, params: }) do
      first.post erasures_path, params:
    end

    receipt = Erasure.where(owner_key: Erasure.key(:owner, @user.github_id)).sole
    first.assert_redirected_to erasure_path(receipt.signed_id(purpose: :erasure_receipt))
    second.assert_redirected_to new_session_path
    assert_empty @user.sessions.reload
    assert_not User.exists?(@user.id)
  end

  private

  def installation_event(action, include_account: true)
    installation = { id: @installation.github_id }
    installation[:account] = { id: @user.github_id, login: @user.login, type: "User" } if include_account
    create(:webhook_delivery, event: "installation", action:, payload: { action:, installation: }).tap { |event| @deliveries << event }
  end

  # The first connection holds the owner lock until PostgreSQL confirms the second is waiting.
  def overlap(waiting:)
    waiter = nil
    Erasure.with_owner(@user.github_id) do
      pids = Queue.new
      waiter = Thread.new do
        ApplicationRecord.connection_pool.with_connection do |db|
          pids << db.raw_connection.backend_pid
          waiting.call
        end
      end
      ApplicationRecord.connection_pool.with_connection do |db|
        Timeout.timeout(10) do
          pid = pids.pop
          until db.execute("SELECT 1 WHERE pg_backend_pid() = ANY(pg_blocking_pids(#{pid}))").any?
            waiter.value unless waiter.alive?
            sleep 0.01
          end
        end
      end
      yield
    end
  ensure
    waiter&.value
  end
end

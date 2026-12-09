require "test_helper"

class ErasureTest < ActiveSupport::TestCase
  test "personal erasure removes identity, invitations, private evidence and sessions while preserving team decisions" do
    user = users(:one)
    token = user.rotate_cli_token!
    session = user.sessions.create!(user_agent: "private", ip_address: "127.0.0.1")
    personal = personal_installation(user)
    app = create(:repository, github_installation: personal, private: true)
    library = create(:library, repository: repositories(:one))
    enrollment = create(:enrollment, producer: library.repository, app:)
    invitation = create(:enrollment, :invitation, consumer_account: personal.account)
    consumer = create(:consumer, :enabled, enrollment:, repository: app, library:)
    shared = create(:comparison, library:, fork: true, fork_approved_at: 1.day.ago, fork_approved_by: user)
    execution = create(:execution, consumer:, comparison: shared, kind: "comparison", advisory: true,
      command: "private-command", workflow_run_id: 123, consumer_sha: "private-sha", evidence: { detail: "private failure" })
    delivery = create(:webhook_delivery, payload: { installation: { id: personal.github_id }, repository: { name: "private" } })

    request = Erasure.remove!(owner_id: user.github_id, installation_number: personal.github_id, user:)
    assert_predicate request, :persisted?
    assert_not User.exists?(user.id)
    assert_nil User.for_cli_token(token)
    assert_not Session.exists?(session.id)
    assert_not GitHubAccount.exists?(personal.account_id)
    assert_not Enrollment.exists?(invitation.id)
    assert_nil shared.reload.fork_approved_by_id
    assert shared.fork_approved_at?
    assert GitHubInstallation.exists?(library.repository.github_installation_id)
    assert_empty delivery.reload.payload
    assert_nil execution.reload.consumer_id
    assert_equal "", execution.command
    assert_nil execution.consumer_sha
    assert_nil execution.workflow_run_id
    assert_empty execution.evidence
    assert_not execution.available?
  end

  test "account erasure keeps the linked analytics IDs for retry and drops queued events" do
    user = users(:one)
    user.update!(github_access_token: nil)
    consent = AnalyticsConsent.create!(user:)
    consent.record!("signed_in")
    consent.revoke!
    erasure = Erasure.remove!(owner_id: user.github_id, installation_number: nil, user:)
    assert_empty AnalyticsEvent.where(analytics_consent_id: consent.id)
    assert_equal [ user.id, consent.id ], erasure.analytics_ids

    client = PosthogClient.new(ingestion_host: "https://capture.example", project_token: "capture",
      api_host: "https://posthog.example", project_id: "1", person_api_key: "deletion")
    request = stub_request(:post, "https://posthog.example/api/projects/1/persons/bulk_delete/")
      .with(body: { distinct_ids: erasure.analytics_ids, delete_events: true })
      .to_return(status: 503).then.to_return_json(status: 202, body: { deletion_errors: [] })
    Rails.configuration.x.stub(:posthog_project_token, "capture") do
      AnalyticsConsent.stub(:client, client) do
        assert_raises(Faraday::ServerError) { erasure.finish! }
        assert_not erasure.reload.completed_at?
        erasure.finish!
        erasure.finish!
      end
    end
    assert erasure.reload.completed_at?
    assert_nil erasure.analytics_ids
    assert_requested request, times: 2
  end

  test "external failures leave a durable request and retries check remote removal before completing" do
    user = users(:one)
    personal = personal_installation(user)
    number = personal.github_id
    owner = { id: user.github_id, type: "User" }
    token = user.github_access_token
    request = Erasure.remove!(owner_id: user.github_id, installation_number: number, user:)
    revoke = stub_request(:delete, %r{/applications/test-client/grant$}).with(body: { access_token: token }.to_json)
      .to_return(status: 403)
    assert_raises(Octokit::Forbidden) { request.finish! }
    assert_nil request.reload.completed_at
    revoke.to_return(status: 204)
    get = stub_request(:get, "https://api.github.com/app/installations/#{number}")
      .to_return_json(body: { id: number, account: owner }).times(2).then.to_return(status: 404)
    uninstall = stub_request(:delete, "https://api.github.com/app/installations/#{number}").to_return(status: 202)
    assert_raises(Erasure::RemotePending) { request.finish! }
    assert_nil request.reload.grant_token
    request.finish!
    request.finish!
    assert request.reload.completed_at?
    assert_nil request.installation_number
    assert_requested revoke, times: 2
    assert_requested uninstall, times: 1
    assert_requested get, times: 3
    assert_nil GitHubInstallation.upsert_from_payload!(id: number, account: owner.merge(login: "previous"))
    stub_request(:get, "https://api.github.com/users/returning/installation")
      .to_return_json(body: { id: number + 1, account: owner })
    assert_nil GitHubInstallation.upsert_from_payload!(id: number - 1, account: owner.merge(login: "returning"))
    new_installation = GitHubInstallation.upsert_from_payload!(id: number + 1, account: owner.merge(login: "returning"))
    assert_equal number + 1, new_installation.github_id
  end

  test "uninstall then erase also removes invitations for an owner without an installation" do
    user = users(:one)
    account = create(:github_account, :user, login: user.login, github_id: user.github_id)
    create(:enrollment, :invitation, consumer_account: account)
    request = Erasure.remove!(owner_id: user.github_id, installation_number: nil, user:)
    assert_equal user.id, request.user_record_id
    assert_not GitHubAccount.exists?(account.id)
  end

  test "a missing token response waits for GitHub's signed revocation before acknowledging deletion" do
    user = users(:one)
    request = Erasure.remove!(owner_id: user.github_id, installation_number: nil, user:)
    stub_request(:delete, %r{/applications/test-client/grant$}).to_return(status: 404)
    assert_raises(Erasure::RemotePending) { request.finish! }
    assert_nil request.reload.completed_at
    stub_request(:post, %r{/applications/test-client/token$}).to_return(status: 404)
    GitHub::Webhooks::GitHubAppAuthorizationHandler.handle(action: "revoked", sender: { id: user.github_id })
    request.reload.finish!
    assert request.reload.completed_at?
    assert_nil request.grant_token
  end

  test "restore replays the journal before exposing an older profile and leaves a later signup alone" do
    user = users(:one)
    copy = user.attributes
    dir = Dir.mktmpdir
    Erasure::Journal.stub(:directory, Pathname(dir)) do
      request = Erasure.remove!(owner_id: user.github_id, installation_number: nil, user:)
      stub_request(:delete, %r{/applications/test-client/grant$}).to_return(status: 204)
      request.finish!
      contents = File.read(Dir["#{dir}/*.json"].sole)
      assert_not_includes contents, user.login
      assert_not_includes contents, user.github_access_token
      request.delete
      User.create!(copy)
      Erasure::Journal.replay!
      assert_not User.exists?(user.id)
      assert Erasure.find(request.id).completed_at?
      replacement = create(:user, github_id: user.github_id)
      Erasure::Journal.replay!
      assert User.exists?(replacement.id)
    end
  ensure
    FileUtils.remove_entry(dir) if dir
  end
end

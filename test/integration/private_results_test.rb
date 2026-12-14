require "test_helper"

# A private app's team alone may see its repository, revision, command and failures. The package
# maintainer sees only its owner and counts by outcome, on every page they can open.
class PrivateResultsTest < ActionDispatch::IntegrationTest
  setup do
    @maintainer = users(:one)
    @producer = repositories(:one)
    @library = create(:library, repository: @producer, name: "billing")
    @app = create(:repository, private: true, name: "secret-ledger")
    @enrollment = create(:enrollment, producer: @producer, app: @app)
    consumer = create(:consumer, :enabled, library: @library, repository: @app, enrollment: @enrollment, command: "bundle exec rspec spec/secret_billing")
    @comparison = create(:comparison, library: @library, status: "completed", completed_at: Time.current, conclusion: "neutral")
    failed = { "artifact" => "f" * 64, "installed" => "f" * 64, "dependencies" => "d" * 64, "status" => "fail", "failure" => "SecretInvoiceTest leaked" }
    create(:execution, kind: "comparison", comparison: @comparison, consumer:, advisory: true, status: "regression", finished_at: Time.current,
      candidate_sha: @comparison.merge_sha, consumer_sha: "9" * 40, workflow_run_id: 4242, evidence: { "base" => [ failed.merge("status" => "pass").except("failure") ], "candidate" => [ failed, failed ] })
    sign_in_as @maintainer
    stub_github_access(@maintainer, repositories: [ @producer ])
    stub_github_organization_membership(@maintainer, @producer.owner, role: "admin")
  end

  test "the package maintainer never sees the private app's details" do
    [ comparisons_path, comparison_path(@comparison), library_path(@library), enrollments_path, enrollment_path(@enrollment) ].each do |path|
      get path
      assert_response :success, path
      [ @app.name, "spec/secret_billing", "SecretInvoiceTest", "9" * 10, "actions/runs/4242" ].each do |secret|
        assert_not_includes response.body, secret, "#{path} revealed #{secret}"
      end
    end

    get comparison_path(@comparison)
    assert_includes response.body, I18n.t("checks.private_apps", count: 1, outcome: I18n.t("coverage_states.regression"))
  end
end

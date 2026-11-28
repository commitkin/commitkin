require "test_helper"

class GitHub::Webhooks::InstallationRepositoriesHandlerTest < ActiveSupport::TestCase
  def setup
    @installation = github_installations(:one)
  end

  test "handles repositories added action" do
    payload = {
      action: "added",
      installation: { id: @installation.github_id },
      repositories_added: [
        {
          id: 1062332673,
          node_id: "R_kgDOTest001",
          name: "commitkin-test",
          full_name: "commitkin-dev/commitkin-test",
          private: true
        }
      ]
    }

    freeze_time do
      assert_enqueued_with(job: DiscoveryJob) do
        assert_difference "Repository.count", 1 do
          GitHub::Webhooks::InstallationRepositoriesHandler.handle(payload)
        end
      end
    end

    repository = Repository.find_by(github_id: 1062332673)
    assert_not_nil repository
    assert_equal "commitkin-test", repository.name
    assert_equal "commitkin-dev/commitkin-test", repository.full_name
    assert_equal true, repository.private
    assert_equal @installation, repository.github_installation
  end

  test "handles repositories removed action" do
    repository = repositories(:one)

    payload = {
      action: "removed",
      installation: { id: @installation.github_id },
      repositories_removed: [
        {
          id: repository.github_id,
          node_id: repository.node_id,
          name: repository.name,
          full_name: repository.full_name,
          private: repository.private
        }
      ]
    }

    assert_difference "Repository.count", -1 do
      GitHub::Webhooks::InstallationRepositoriesHandler.handle(payload)
    end

    assert_raises(ActiveRecord::RecordNotFound) do
      Repository.find(repository.id)
    end
  end

  test "handles missing installation gracefully" do
    payload = {
      action: "added",
      installation: { id: 99999999 },
      repositories_added: [
        {
          id: 1062332675,
          node_id: "R_kgDOTest002",
          name: "commitkin-missing",
          full_name: "commitkin-dev/commitkin-missing",
          private: true
        }
      ]
    }

    assert_no_difference "Repository.count" do
      GitHub::Webhooks::InstallationRepositoriesHandler.handle(payload)
    end
  end

  test "upserts repository but skips syncing when installation is suspended" do
    @installation.update!(suspended_at: 1.hour.ago)

    payload = {
      action: "added",
      installation: { id: @installation.github_id },
      repositories_added: [
        {
          id: 1062332676,
          node_id: "R_kgDOTest003",
          name: "commitkin-suspended",
          full_name: "commitkin-dev/commitkin-suspended",
          private: true
        }
      ]
    }

    assert_difference "Repository.count", 1 do
      GitHub::Webhooks::InstallationRepositoriesHandler.handle(payload)
    end

    repository = Repository.find_by(github_id: 1062332676)
    assert_not_nil repository
    assert_equal "commitkin-suspended", repository.name
    assert_equal "commitkin-dev/commitkin-suspended", repository.full_name
    assert_equal @installation, repository.github_installation

    assert_no_enqueued_jobs only: DiscoveryJob
  end
end

require "test_helper"

class GitHub::Webhooks::RepositoryHandlerTest < ActiveSupport::TestCase
  def setup
    @installation = github_installations(:one)
    @repository = repositories(:one)
  end

  test "handles renamed action with upsert" do
    payload = {
      action: "renamed",
      installation: { id: @installation.github_id },
      repository: {
        id: @repository.github_id,
        name: "commitkin-renamed",
        full_name: "commitkin-dev/commitkin-renamed",
        private: @repository.private,
        default_branch: "main"
      }
    }

    assert_no_difference "Repository.count" do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end

    @repository.reload
    assert_equal "commitkin-renamed", @repository.name
    assert_equal "commitkin-dev/commitkin-renamed", @repository.full_name
  end

  test "handles edited action with upsert" do
    payload = {
      action: "edited",
      installation: { id: @installation.github_id },
      repository: {
        id: @repository.github_id,
        name: @repository.name,
        full_name: @repository.full_name,
        private: true,
        default_branch: "develop"
      }
    }

    assert_no_difference "Repository.count" do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end

    @repository.reload
    assert_equal true, @repository.private
    assert_equal "develop", @repository.default_branch
  end

  test "handles privatized action with upsert" do
    payload = {
      action: "privatized",
      installation: { id: @installation.github_id },
      repository: {
        id: @repository.github_id,
        name: @repository.name,
        full_name: @repository.full_name,
        private: true,
        default_branch: @repository.default_branch
      }
    }

    assert_no_difference "Repository.count" do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end

    @repository.reload
    assert_equal true, @repository.private
  end

  test "handles publicized action with upsert" do
    @repository.update!(private: true)

    payload = {
      action: "publicized",
      installation: { id: @installation.github_id },
      repository: {
        id: @repository.github_id,
        name: @repository.name,
        full_name: @repository.full_name,
        private: false,
        default_branch: @repository.default_branch
      }
    }

    assert_no_difference "Repository.count" do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end

    @repository.reload
    assert_equal false, @repository.private
  end

  test "handles transferred action with new installation" do
    new_installation = github_installations(:two)

    payload = {
      action: "transferred",
      installation: { id: new_installation.github_id },
      repository: {
        id: @repository.github_id,
        name: @repository.name,
        full_name: "test-org/commitkin",
        private: @repository.private,
        default_branch: @repository.default_branch
      }
    }

    assert_no_difference "Repository.count" do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end

    @repository.reload
    assert_equal new_installation, @repository.github_installation
    assert_equal "test-org/commitkin", @repository.full_name
  end

  test "handles deleted action" do
    payload = {
      action: "deleted",
      installation: { id: @installation.github_id },
      repository: {
        id: @repository.github_id,
        name: @repository.name,
        full_name: @repository.full_name
      }
    }

    assert_difference "Repository.count", -1 do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end

    assert_nil Repository.find_by(github_id: @repository.github_id)
  end

  test "handles archived action" do
    payload = {
      action: "archived",
      installation: { id: @installation.github_id },
      repository: {
        id: @repository.github_id,
        full_name: @repository.full_name
      }
    }

    assert_no_difference "Repository.count" do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end

    @repository.reload
    assert_equal true, @repository.archived
  end

  test "handles unarchived action" do
    @repository.update!(archived: true)

    payload = {
      action: "unarchived",
      installation: { id: @installation.github_id },
      repository: {
        id: @repository.github_id,
        full_name: @repository.full_name
      }
    }

    assert_no_difference "Repository.count" do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end

    @repository.reload
    assert_equal false, @repository.archived
  end

  test "skips upsert when installation is unknown" do
    payload = {
      action: "renamed",
      installation: { id: 99999999 },
      repository: {
        id: @repository.github_id,
        name: "commitkin-renamed",
        full_name: "commitkin-dev/commitkin-renamed",
        private: @repository.private,
        default_branch: "main"
      }
    }

    assert_no_difference "Repository.count" do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end

    @repository.reload
    assert_equal "commitkin", @repository.name
    assert_equal "commitkin-dev/commitkin", @repository.full_name
  end

  test "ignores unrelated repository actions without expiring cached access" do
    payload = {
      action: "created",
      installation: { id: @installation.github_id },
      repository: {
        id: @repository.github_id,
        full_name: @repository.full_name
      }
    }

    assert_not_called(User::Access, :expire_all) do
      assert_no_changes -> { @repository.reload.updated_at } do
        GitHub::Webhooks::RepositoryHandler.handle(payload)
      end
    end
  end

  test "renamed and non-visibility edited webhooks do not expire cached access" do
    rename_payload = {
      action: "renamed",
      installation: { id: @installation.github_id },
      repository: { id: @repository.github_id, name: "renamed", private: @repository.private, default_branch: "main" }
    }
    edit_payload = {
      action: "edited",
      installation: { id: @installation.github_id },
      repository: { id: @repository.github_id, name: "renamed", private: @repository.private, default_branch: "develop" }
    }

    assert_not_called(User::Access, :expire_all) do
      GitHub::Webhooks::RepositoryHandler.handle(rename_payload)
      GitHub::Webhooks::RepositoryHandler.handle(edit_payload)
    end
  end

  test "editing an internal repository to private expires cached access" do
    payload = {
      action: "edited",
      installation: { id: @installation.github_id },
      repository: { id: @repository.github_id, name: @repository.name, visibility: "internal", default_branch: "main" }
    }
    Repository.upsert_from_payload!(payload[:repository], @installation)
    assert @repository.reload.private?

    payload[:repository][:visibility] = "private"
    assert_called(User::Access, :expire_all) do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end
  end

  test "visibility and archival webhooks expire cached access" do
    payload = {
      action: "edited",
      installation: { id: @installation.github_id },
      repository: { id: @repository.github_id, name: @repository.name, private: !@repository.private, default_branch: "main" }
    }

    assert_called(User::Access, :expire_all) do
      GitHub::Webhooks::RepositoryHandler.handle(payload)
    end
  end
end

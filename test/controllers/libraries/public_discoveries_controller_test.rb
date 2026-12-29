require "test_helper"

class Libraries::PublicDiscoveriesControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @library = create(:library, repository: @producer, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")
    sign_in_as @user
  end

  test "an admin can enqueue public Go consumer discovery" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")

    assert_enqueued_with(job: PublicGoDiscoveryJob, args: [ @library ]) do
      post library_public_discovery_path(@library)
    end
    assert_redirected_to library_path(@library)
  end

  test "an admin can enqueue on-demand symbol gap lookup for uncovered symbols" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")

    assert_enqueued_with(job: PublicGoSymbolGapJob, args: [ @library, { symbols: [ "example.org/prices.New", "example.org/prices.Format" ] } ]) do
      post library_public_discovery_path(@library), params: { symbols: "example.org/prices.New, example.org/prices.Format" }
    end
    assert_redirected_to library_path(@library)
  end

  test "a non-admin cannot trigger public Go consumer discovery" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "member")

    assert_no_enqueued_jobs do
      post library_public_discovery_path(@library)
    end
    assert_redirected_to libraries_path
  end

  test "private Go libraries do not allow public consumer discovery" do
    @producer.update!(private: true)
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")

    assert_no_enqueued_jobs do
      post library_public_discovery_path(@library)
    end
    assert_response :not_found
  end
end

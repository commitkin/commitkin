require "test_helper"

class Libraries::PublicConsumerSuggestionsControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @library = create(:library, repository: @producer, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")
    @suggestion = create(:public_consumer_suggestion, library: @library)
    sign_in_as @user
  end

  test "an admin can dismiss a public consumer suggestion" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")

    delete library_public_consumer_suggestion_path(@library, @suggestion)

    assert_redirected_to library_path(@library)
    assert @suggestion.reload.dismissed?
  end

  test "a non-admin cannot dismiss a public consumer suggestion" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "member")

    delete library_public_consumer_suggestion_path(@library, @suggestion)

    assert_redirected_to libraries_path
    assert_not @suggestion.reload.dismissed?
  end
end

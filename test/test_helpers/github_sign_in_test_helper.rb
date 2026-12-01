module GitHubSignInTestHelper
  def with_github_sign_in(user)
    config = OmniAuth.config
    config.stub(:test_mode, true) do
      config.stub(:mock_auth, config.mock_auth.dup) do
        config.add_mock(:github, uid: user.github_id.to_s,
          info: { nickname: user.login, name: user.name, image: user.avatar_url },
          credentials: { token: user.github_access_token })
        yield
      end
    end
  end
end
